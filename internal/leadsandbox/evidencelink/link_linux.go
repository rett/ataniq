// Package evidencelink carries a single offline qualification exchange
// between a holder and its trusted pre-exec measurement child on Linux.
// It has no listener, starts no process and grants no launch authority.
// The caller controls inheritance, authenticates both opaque messages and
// verifies the returned probe line. Successful transport proves none of these.
package evidencelink

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ErrLink covers all refusals except context cancellation and expiry.
// Neither peer bytes nor measurement diagnostics are returned in errors.
var ErrLink = errors.New("evidence link failed")

// MaxDuration bounds each endpoint even without a caller deadline.
const MaxDuration = 30 * time.Second

// Holder owns the socketpair and any recipient pin. Copies share one attempt.
type Holder struct {
	local, peer *os.File
	state       *atomic.Uint32
	recipient   *recipient
	// V2 only. All copies can interrupt the rendezvous or the private
	// exchange. A nil value inside active means Close won the race.
	active *atomic.Pointer[os.File]
}

const (
	awaitingSend uint32 = iota
	sending
	ready
	spent
)

// New creates a private stream socketpair. Defer Holder.Close immediately,
// including for a failed child start. The returned file is borrowed solely
// for the trusted child's ExtraFiles. Do not duplicate it or pass it to
// any other process. Call Exchange as soon as that child has started.
func New() (*Holder, *os.File, error) {
	h, err := newHolder(ready)
	if err != nil {
		return nil, nil, err
	}
	return h, h.peer, nil
}

func newHolder(initial uint32) (*Holder, error) {
	pair, err := newSocketPair()
	if err != nil {
		return nil, err
	}
	return pair.holder(initial, nil), nil
}

// An unbound pair has no transfer or exchange operations.
type socketPair struct {
	local, peer *os.File
}

func newSocketPair() (*socketPair, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, ErrLink
	}
	return &socketPair{
		local: os.NewFile(uintptr(fds[0]), "evidence-holder"),
		peer:  os.NewFile(uintptr(fds[1]), "evidence-child"),
	}, nil
}

func (p *socketPair) close() {
	p.peer.Close()
	p.local.Close()
}

func (p *socketPair) holder(initial uint32, pin *recipient) *Holder {
	h := &Holder{local: p.local, peer: p.peer, state: new(atomic.Uint32), recipient: pin}
	h.state.Store(initial)
	return h
}

// Close abandons the exchange. It is safe to call repeatedly.
func (h *Holder) Close() {
	if h != nil && h.state != nil {
		h.state.Store(spent)
		h.peer.Close()
		if h.active == nil {
			h.local.Close()
		} else if f := h.active.Swap(nil); f != nil {
			f.Close()
		}
		if h.recipient != nil {
			h.recipient.pin.Close()
		}
	}
}

// Response carries the opaque reply and the exact bytes it must bind,
// including the final LF. No line parsing or normalization is performed.
type Response struct {
	Reply, ProbeLine []byte
}

// Exchange drops any remaining copy of the child's endpoint, sends the
// bootstrap and request, and consumes one response. It closes the link
// even on invalid input. Supply a fresh measurement-only key and context
// in bootstrap, never a launch control secret. The caller owns those bytes
// and should erase them after use. Exchange cannot inspect their meaning.
// A gate holder refuses Exchange until SendPeer succeeds. A strict holder
// verifies the receipt (V1) or private return (V2) within the frame deadline.
func (h *Holder) Exchange(ctx context.Context, bootstrap, request []byte) (Response, error) {
	if h == nil || h.state == nil || !h.state.CompareAndSwap(ready, spent) {
		return Response{}, ErrLink
	}
	h.peer.Close()
	if h.recipient != nil {
		defer h.recipient.pin.Close()
	}
	local := h.local
	if h.active != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, MaxDuration)
		defer cancel()
		var err error
		local, err = h.receivePrivate(ctx)
		if err != nil {
			return Response{}, err
		}
	}
	var response Response
	err := transact(ctx, local, func(ctx context.Context) error {
		if h.recipient != nil && (!h.verified(ctx, local) || contextError(ctx) != nil) {
			return ErrLink
		}
		if toChild.write(local, bootstrap, request) != nil || !finishWrite(local) {
			return ErrLink
		}
		var err error
		response.Reply, response.ProbeLine, err = toHolder.read(local)
		return err
	})
	if err != nil {
		return Response{}, err
	}
	return response, nil
}

func (h *Holder) verified(ctx context.Context, local *os.File) bool {
	if h.active == nil {
		return h.recipient.prove(local)
	}
	// V2 has already verified both identities. Recheck liveness immediately
	// before writing, and never write to the rendezvous.
	return local != h.local && h.active.Load() == local && h.recipient.confirm(ctx) && h.active.Load() == local
}

// Measure must honor the context and authenticate the request before use.
// Its inputs are borrowed only for this call. Its errors stay in the child.
type Measure func(ctx context.Context, bootstrap, request []byte) (Response, error)

// Serve takes exclusive ownership of the inherited or received peer, restores
// close-on-exec before measurement and closes it on every return. Call this
// once in the trusted child before starting any other process. Measure runs
// synchronously, only after the complete request and EOF.
func Serve(ctx context.Context, inherited *os.File, measure Measure) error {
	if inherited == nil {
		return ErrLink
	}
	return transact(ctx, inherited, func(ctx context.Context) error {
		if measure == nil || !prepareChild(inherited) {
			return ErrLink
		}
		bootstrap, request, err := toChild.read(inherited)
		if err != nil {
			return ErrLink
		}
		defer clear(bootstrap)
		defer clear(request)
		if ctx.Err() != nil {
			return ErrLink
		}
		response, err := measure(ctx, bootstrap, request)
		if err != nil || ctx.Err() != nil ||
			toHolder.write(inherited, response.Reply, response.ProbeLine) != nil || !finishWrite(inherited) {
			return ErrLink
		}
		return nil
	})
}

// Use Control so cancellation cannot close and recycle an fd mid-syscall.
func prepareChild(f *os.File) bool {
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	var ok bool
	err = raw.Control(func(fd uintptr) {
		_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_SETFD, syscall.FD_CLOEXEC)
		ok = errno == 0 && pairEndpoint(int(fd))
	})
	return err == nil && ok
}

func pairEndpoint(fd int) bool {
	kind, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	return err == nil && kind == syscall.SOCK_STREAM &&
		unnamed(fd, unix.SYS_GETSOCKNAME) && unnamed(fd, unix.SYS_GETPEERNAME)
}

// Go decodes both an unnamed socket and the empty abstract name as "@".
// Only the former returns just the family, with no sun_path bytes.
func unnamed(fd int, op uintptr) bool {
	var addr unix.RawSockaddrUnix
	size := uint32(unsafe.Sizeof(addr))
	_, _, errno := unix.Syscall(op, uintptr(fd), uintptr(unsafe.Pointer(&addr)), uintptr(unsafe.Pointer(&size)))
	return errno == 0 && unnamedAddress(addr, size)
}

func unnamedAddress(addr unix.RawSockaddrUnix, size uint32) bool {
	return addr.Family == unix.AF_UNIX && size == uint32(unsafe.Offsetof(addr.Path))
}

func finishWrite(f *os.File) bool {
	raw, err := f.SyscallConn()
	if err != nil {
		return false
	}
	var shutdown error
	err = raw.Control(func(fd uintptr) {
		shutdown = syscall.Shutdown(int(fd), syscall.SHUT_WR)
	})
	return err == nil && shutdown == nil
}

func transact(parent context.Context, f *os.File, exchange func(context.Context) error) error {
	defer f.Close()
	ctx, cancel := context.WithTimeout(parent, MaxDuration)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.SetDeadline(deadline); err != nil {
		return ErrLink
	}
	stop := context.AfterFunc(ctx, func() { f.Close() })
	defer stop()
	err := exchange(ctx)
	if cause := contextError(ctx); cause != nil {
		return cause
	}
	return err
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The I/O deadline may fire before the context timer runs.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}
