package evidencelink

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"ataniq/internal/leadsandbox/assert"

	"golang.org/x/sys/unix"
)

// Version 1 of the endpoint handoff. Distinct from admission and release.
// This byte is neither protocol negotiation nor proof of peer identity.
const peerMarkerV1 byte = 0xe1

// NewGateV1 makes a holder whose peer can leave only through SendPeer.
// Defer Close immediately. Both parties must independently select this mode
// and authenticate a private, connected Unix stream gate for this attempt.
// Keep exclusive use of each direction during its transfer, including all
// aliases. Use a trusted syscall.Conn (such as *net.UnixConn or *os.File)
// without buffered readers, concurrent release, retry or fallback.
// The holder's gate-noise reader in the reverse direction stays active.
// The caller must abandon the attempt on any error and separately verify
// the exchange, including the exact returned report, before any release.
func NewGateV1() (*Holder, error) {
	return newHolder(awaitingSend)
}

// SendPeer borrows gate solely to send the holder's own endpoint once.
// Supply the independently expected profile digest and the exact report
// read from this gate, including LF. Keep both stable until return.
// Even an ambiguous send consumes the attempt. Only success permits Exchange.
// In strict V2 this sends only a rendezvous. Exchange verifies the return.
func (h *Holder) SendPeer(ctx context.Context, gate syscall.Conn, profile string, line []byte) error {
	if h == nil || h.state == nil || !h.state.CompareAndSwap(awaitingSend, sending) {
		return ErrLink
	}
	ctx, cancel := context.WithTimeout(ctx, MaxDuration)
	defer cancel()
	err := h.send(ctx, gate, profile, line)
	if cause := contextError(ctx); cause != nil {
		err = cause
	}
	if err == nil && !h.state.CompareAndSwap(sending, ready) {
		err = ErrLink
	}
	if err != nil {
		h.Close()
	}
	return err
}

func (h *Holder) send(ctx context.Context, gate syscall.Conn, profile string, line []byte) error {
	if gate == nil || contextError(ctx) != nil || !allOK(profile, line) {
		return ErrLink
	}
	raw, err := gate.SyscallConn()
	if err != nil {
		return ErrLink
	}
	peer, err := h.peer.SyscallConn()
	if err != nil {
		return ErrLink
	}
	// Pin both descriptors across sendmsg, even if Close races the call.
	// Never retry, including EINTR, EAGAIN or a short write.
	marker := peerMarkerV1
	if h.recipient != nil {
		if !h.recipient.live() {
			return ErrLink
		}
		marker = strictMarkerV1
		if h.active != nil {
			marker = strictMarkerV2
		}
	}
	var sent bool
	err = raw.Control(func(g uintptr) {
		if !unixStream(int(g)) {
			return
		}
		err := peer.Control(func(p uintptr) {
			if !validPeer(p, g) || contextError(ctx) != nil || h.state.Load() != sending {
				return
			}
			n, err := unix.SendmsgN(int(g), []byte{marker}, unix.UnixRights(int(p)), nil,
				unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
			sent = err == nil && n == 1
		})
		if h.peer.Close() != nil || err != nil {
			sent = false
		}
	})
	if err != nil || !sent {
		return ErrLink
	}
	return nil
}

func allOK(profile string, line []byte) bool {
	r, err := assert.ParseProbeLine(line)
	if err != nil || r.Digest != profile || !bytes.Equal(line, assert.EncodeLine(r)) {
		return false
	}
	for _, result := range r.Results {
		if result.Status != assert.StatusOK {
			return false
		}
	}
	return true
}

func unixStream(fd int) bool {
	kind, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	peer, perr := syscall.Getpeername(fd)
	_, unixPeer := peer.(*syscall.SockaddrUnix)
	return err == nil && kind == syscall.SOCK_STREAM && perr == nil && unixPeer
}

func validPeer(peer, gate uintptr) bool {
	flags, err := unix.FcntlInt(peer, unix.F_GETFL, 0)
	fdFlags, ferr := unix.FcntlInt(peer, unix.F_GETFD, 0)
	if err != nil || flags != unix.O_RDWR|unix.O_NONBLOCK ||
		ferr != nil || fdFlags != unix.FD_CLOEXEC || !pairEndpoint(int(peer)) {
		return false
	}
	// SCM_RIGHTS installs a new descriptor even for the gate itself.
	var a, b unix.Stat_t
	return unix.Fstat(int(peer), &a) == nil && unix.Fstat(int(gate), &b) == nil &&
		(a.Dev != b.Dev || a.Ino != b.Ino)
}

// GateReceiver borrows the probe's gate. Copies share a single attempt.
type GateReceiver struct {
	gate   syscall.Conn
	used   *atomic.Bool
	marker byte
}

// NewGateReceiverV1 must be called exactly once per gate under NewGateV1's
// prerequisites. The probe must have written its complete all-OK report
// and must retain its exact bytes for the measurement and release checks.
func NewGateReceiverV1(gate syscall.Conn) *GateReceiver {
	return &GateReceiver{gate: gate, used: new(atomic.Bool), marker: peerMarkerV1}
}

// Receive takes just the handoff, leaving the subsequent release on gate.
// Pass the returned file to Serve or close it. Failure is terminal, including
// cancellation or expiry at the earlier of the caller deadline and MaxDuration.
func (r *GateReceiver) Receive(ctx context.Context) (*os.File, error) {
	if r == nil || r.used == nil || r.used.Swap(true) || r.gate == nil {
		return nil, ErrLink
	}
	ctx, cancel := context.WithTimeout(ctx, MaxDuration)
	defer cancel()
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	raw, err := r.gate.SyscallConn()
	if err != nil {
		return nil, ErrLink
	}
	// Control pins the borrowed fd only for nonblocking work. Never change
	// its flags or deadlines, or close it to interrupt a blocked reader.
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		var peer *os.File
		var again bool
		err := raw.Control(func(g uintptr) {
			if unixStream(int(g)) && contextError(ctx) == nil {
				peer, again = receivePeer(g, r.marker)
			}
		})
		if cause := contextError(ctx); cause != nil || err != nil {
			if peer != nil {
				peer.Close()
			}
			if cause != nil {
				return nil, cause
			}
			return nil, ErrLink
		}
		if !again {
			if peer == nil {
				return nil, ErrLink
			}
			if r.marker == strictMarkerV2 {
				return returnPrivate(ctx, peer)
			}
			if r.marker == strictMarkerV1 {
				if err := sendReceipt(ctx, peer); err != nil {
					peer.Close()
					return nil, err
				}
			}
			return peer, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func receivePeer(gate uintptr, marker byte) (*os.File, bool) {
	// On Linux ancillary data is a stream barrier. One spare byte catches
	// an oversized marker in this sendmsg without reading the next write.
	var data [2]byte
	control := make([]byte, unix.CmsgSpace(4))
	n, size, flags, _, err := unix.Recvmsg(int(gate), data[:], control, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	if err != nil && size == 0 {
		return nil, err == unix.EAGAIN || (marker != strictMarkerV2 && err == unix.EINTR)
	}
	// Take responsibility for installed rights even on truncation, a bad
	// marker or EOF. Linux discards any rights that didn't fit.
	fd := takeRight(control[:size])
	if fd < 0 {
		return nil, false
	}
	if err != nil || n != 1 || data[0] != marker || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 ||
		!validPeer(uintptr(fd), gate) {
		unix.Close(fd)
		return nil, false
	}
	return os.NewFile(uintptr(fd), "evidence-child"), false
}

// takeRight accepts exactly one SCM_RIGHTS with one fd. Even a buffer
// sized for one fd can fit two in the alignment padding. Close every
// installed descriptor on refusal, including unexpected SCM_PIDFD.
func takeRight(control []byte) int {
	single := len(control) == unix.CmsgSpace(4)
	for len(control) >= unix.CmsgLen(0) {
		h, data, rest, err := unix.ParseOneSocketControlMessage(control)
		if err != nil {
			break
		}
		control = rest
		if h.Level != unix.SOL_SOCKET || (h.Type != unix.SCM_RIGHTS && h.Type != unix.SCM_PIDFD) {
			continue
		}
		if single && h.Type == unix.SCM_RIGHTS && len(data) == 4 {
			return int(binary.NativeEndian.Uint32(data))
		}
		for len(data) >= 4 {
			unix.Close(int(binary.NativeEndian.Uint32(data)))
			data = data[4:]
		}
	}
	return -1
}
