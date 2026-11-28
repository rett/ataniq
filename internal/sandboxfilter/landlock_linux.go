package sandboxfilter

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

var (
	// ErrLandlockMissing: the kernel has no Landlock, or it is switched off.
	ErrLandlockMissing = errors.New("sandboxfilter: landlock unavailable")
	// ErrLandlockABI: the kernel's Landlock ABI is below the one required.
	ErrLandlockABI = errors.New("sandboxfilter: landlock ABI below the required one")
	// ErrLandlockRights: the kernel does not accept every file right its own
	// ABI version promises, or a probe failed for a reason that is not "unknown
	// right"; the handled set could not be trusted.
	ErrLandlockRights = errors.New("sandboxfilter: landlock handled set incomplete")
	// ErrLandlockThreads: the ruleset could not be applied to every thread.
	ErrLandlockThreads = errors.New("sandboxfilter: landlock cannot cover every thread")
)

// rulesetAttr is struct landlock_ruleset_attr. A kernel that knows fewer
// fields accepts a larger struct only while the extra fields are zero.
type rulesetAttr struct {
	handledFS, handledNet, scoped uint64
}

// The rights this build knows. The kernel's ABI decides which of them it
// accepts: each is probed on its own, so a right the kernel does not know is
// left out and a newer kernel's right missing from these lists is not handled.
var (
	fsRights = [...]uint64{
		unix.LANDLOCK_ACCESS_FS_EXECUTE, unix.LANDLOCK_ACCESS_FS_WRITE_FILE, unix.LANDLOCK_ACCESS_FS_READ_FILE,
		unix.LANDLOCK_ACCESS_FS_READ_DIR, unix.LANDLOCK_ACCESS_FS_REMOVE_DIR, unix.LANDLOCK_ACCESS_FS_REMOVE_FILE,
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR, unix.LANDLOCK_ACCESS_FS_MAKE_DIR, unix.LANDLOCK_ACCESS_FS_MAKE_REG,
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK, unix.LANDLOCK_ACCESS_FS_MAKE_FIFO, unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK,
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM, unix.LANDLOCK_ACCESS_FS_REFER, unix.LANDLOCK_ACCESS_FS_TRUNCATE,
		unix.LANDLOCK_ACCESS_FS_IOCTL_DEV, unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX,
	}
	netRights = [...]uint64{
		unix.LANDLOCK_ACCESS_NET_BIND_TCP, unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
		unix.LANDLOCK_ACCESS_NET_BIND_UDP, unix.LANDLOCK_ACCESS_NET_CONNECT_SEND_UDP,
	}
	scopes = [...]uint64{unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET, unix.LANDLOCK_SCOPE_SIGNAL}
)

// requiredFS is the set of file rights a kernel reporting ABI abi must accept:
// ABI 1 has the first thirteen, REFER arrives with 2, TRUNCATE with 3 and
// IOCTL_DEV with 5. A kernel that reports an ABI but rejects one of these
// would leave that access open, so the helper refuses it.
func requiredFS(abi int) uint64 {
	r := uint64(1<<13 - 1) // EXECUTE .. MAKE_SYM
	if abi >= 2 {
		r |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		r |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		r |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	return r
}

// landlockSys is the kernel interface; tests replace it.
type landlockSys interface {
	// Version is the kernel's Landlock ABI version.
	Version() (int, error)
	// Create makes a ruleset and returns its descriptor.
	Create(a rulesetAttr) (int, error)
	Close(fd int)
	// Restrict applies the ruleset to every thread of the process, now and
	// for every thread started later.
	Restrict(fd int) error
}

// RestrictFiles irreversibly takes away this process's access to the file
// system: it creates a Landlock ruleset that handles every filesystem right
// the running kernel knows (and its network and scope rights), adds no rule,
// and applies it to every thread. Open files, pipes and sockets already held
// keep working; nothing can be opened, created, executed or removed by path.
//
// It fails closed. If the kernel has no Landlock it returns ErrLandlockMissing,
// if its ABI is below minABI (at least 1) it returns ErrLandlockABI, and if
// a probe fails for any reason but an unknown right, or the kernel does not
// accept every file right of the ABI it reports, it returns that failure
// (ErrLandlockRights for the second). In none of these cases is anything
// applied, and the caller must not run on with seccomp alone. It returns the
// kernel's ABI version.
func RestrictFiles(minABI int) (int, error) {
	if err := RequireArch(runtime.GOARCH); err != nil {
		return 0, err
	}
	return restrictFiles(kernelLandlock{}, minABI)
}

func restrictFiles(sys landlockSys, minABI int) (int, error) {
	minABI = max(minABI, 1)
	abi, err := sys.Version()
	if err != nil {
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			return 0, fmt.Errorf("%w: %v", ErrLandlockMissing, err)
		}
		return 0, fmt.Errorf("sandboxfilter: landlock version: %w", err)
	}
	if abi < minABI {
		return abi, fmt.Errorf("%w: kernel has %d, need %d", ErrLandlockABI, abi, minABI)
	}
	var attr rulesetAttr
	for _, r := range fsRights {
		ok, err := supported(sys, rulesetAttr{handledFS: r})
		if err != nil {
			return abi, err
		}
		if ok {
			attr.handledFS |= r
		}
	}
	for _, r := range netRights {
		ok, err := supported(sys, rulesetAttr{handledNet: r})
		if err != nil {
			return abi, err
		}
		if ok {
			attr.handledNet |= r
		}
	}
	for _, r := range scopes {
		ok, err := supported(sys, rulesetAttr{scoped: r})
		if err != nil {
			return abi, err
		}
		if ok {
			attr.scoped |= r
		}
	}
	// The first right exists since ABI 1: without it the kernel's answer
	// above was not Landlock's.
	if attr.handledFS&unix.LANDLOCK_ACCESS_FS_EXECUTE == 0 {
		return abi, fmt.Errorf("%w: no filesystem right accepted", ErrLandlockMissing)
	}
	if missing := requiredFS(abi) &^ attr.handledFS; missing != 0 {
		return abi, fmt.Errorf("%w: kernel reports ABI %d but rejects file rights %#x", ErrLandlockRights, abi, missing)
	}
	fd, err := sys.Create(attr)
	if err != nil {
		return abi, fmt.Errorf("sandboxfilter: landlock ruleset: %w", err)
	}
	defer sys.Close(fd)
	if err := sys.Restrict(fd); err != nil {
		return abi, err
	}
	return abi, nil
}

// supported probes one right. Only EINVAL means the kernel does not know it;
// any other error (no memory, a filter, a failed call) leaves the answer
// unknown, and the helper fails instead of guessing.
func supported(sys landlockSys, a rulesetAttr) (bool, error) {
	fd, err := sys.Create(a)
	if err != nil {
		if errors.Is(err, unix.EINVAL) {
			return false, nil
		}
		return false, fmt.Errorf("sandboxfilter: landlock probe %#x %#x %#x: %w", a.handledFS, a.handledNet, a.scoped, err)
	}
	sys.Close(fd)
	return true, nil
}

type kernelLandlock struct{}

func (kernelLandlock) Version() (int, error) {
	v, _, e := unix.RawSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0, e
	}
	return int(v), nil
}

func (kernelLandlock) Create(a rulesetAttr) (int, error) {
	fd, _, e := unix.RawSyscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&a)), unsafe.Sizeof(a), 0)
	if e != 0 {
		return -1, e
	}
	return int(fd), nil
}

func (kernelLandlock) Close(fd int) { unix.Close(fd) }

func (kernelLandlock) Restrict(fd int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	// One call that the kernel applies to every thread at once.
	_, _, e := unix.RawSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(fd), unix.LANDLOCK_RESTRICT_SELF_TSYNC, 0)
	if e == 0 {
		return nil
	}
	if e != unix.EINVAL {
		return e
	}
	// A kernel without the flag restricts the calling thread only. The Go
	// runtime can make the call on every thread when no C code is linked in.
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0); e != 0 {
		return fmt.Errorf("%w: no_new_privs: %v", ErrLandlockThreads, e)
	}
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(fd), 0, 0); e != 0 {
		return fmt.Errorf("%w: %v", ErrLandlockThreads, e)
	}
	return nil
}
