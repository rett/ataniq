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
)

// ErrLink covers all refusals except context cancellation and expiry.
// Neither peer bytes nor measurement diagnostics are returned in errors.
var ErrLink = errors.New("evidence link failed")

// MaxDuration bounds each endpoint even without a caller deadline.
const MaxDuration = 30 * time.Second

// Holder owns both local descriptors. Copies share the one exchange.
type Holder struct {
	local, peer *os.File
	used        *atomic.Bool
}

// New creates a private stream socketpair. Defer Holder.Close immediately,
// including for a failed child start. The returned file is borrowed solely
// for the trusted child's ExtraFiles. Do not duplicate it or pass it to
// any other process. Call Exchange as soon as that child has started.
func New() (*Holder, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, nil, ErrLink
	}
	h := &Holder{
		local: os.NewFile(uintptr(fds[0]), "evidence-holder"),
		peer:  os.NewFile(uintptr(fds[1]), "evidence-child"),
		used:  new(atomic.Bool),
	}
	return h, h.peer, nil
}

// Close abandons the exchange. It is safe to call repeatedly.
func (h *Holder) Close() {
	if h != nil && h.used != nil {
		h.used.Store(true)
		h.peer.Close()
		h.local.Close()
	}
}

// Response carries the opaque reply and the exact bytes it must bind,
// including the final LF. No line parsing or normalization is performed.
type Response struct {
	Reply, ProbeLine []byte
}

// Exchange drops the holder's copy of the child's endpoint, sends the
// bootstrap and request, and consumes one response. It closes the link
// even on invalid input. Supply a fresh measurement-only key and context
// in bootstrap, never a launch control secret. The caller owns those bytes
// and should erase them after use. Exchange cannot inspect their meaning.
func (h *Holder) Exchange(ctx context.Context, bootstrap, request []byte) (Response, error) {
	if h == nil || h.used == nil || !h.used.CompareAndSwap(false, true) {
		return Response{}, ErrLink
	}
	h.peer.Close()
	var response Response
	err := transact(ctx, h.local, func(context.Context) error {
		if toChild.write(h.local, bootstrap, request) != nil || !finishWrite(h.local) {
			return ErrLink
		}
		var err error
		response.Reply, response.ProbeLine, err = toHolder.read(h.local)
		return err
	})
	if err != nil {
		return Response{}, err
	}
	return response, nil
}

// Measure must honor the context and authenticate the request before use.
// Its inputs are borrowed only for this call. Its errors stay in the child.
type Measure func(ctx context.Context, bootstrap, request []byte) (Response, error)

// Serve takes exclusive ownership of the file inherited from New, restores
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
		kind, err := syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_TYPE)
		local, lerr := syscall.Getsockname(int(fd))
		peer, perr := syscall.Getpeername(int(fd))
		ok = errno == 0 && err == nil && kind == syscall.SOCK_STREAM &&
			lerr == nil && perr == nil && unnamed(local) && unnamed(peer)
	})
	return err == nil && ok
}

// Linux syscall represents the unnamed address of a pair as "@".
func unnamed(addr syscall.Sockaddr) bool {
	a, ok := addr.(*syscall.SockaddrUnix)
	return ok && (a.Name == "@" || a.Name == "")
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
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	// The I/O deadline may fire before the context timer runs.
	if !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}
