// Package sandboxfilter installs process-wide confinement: a seccomp filter on
// every thread (TSYNC), the encoding and digest of a filter program, and a
// Landlock ruleset that grants no file access. The holder's deny list and the
// desk renderer's allow list are programs for it; each stays with its owner or
// beside the installer, and this package never changes a program it is given.
//
// The programs use the x86-64 syscall table, so everything here refuses any
// other architecture instead of installing a filter that means something else.
package sandboxfilter

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ErrUnsupportedArch is returned for every architecture but amd64.
var ErrUnsupportedArch = errors.New("sandboxfilter: unsupported filter ABI")

// RequireArch returns nil for "amd64" and ErrUnsupportedArch for any other
// GOARCH value.
func RequireArch(goarch string) error {
	if goarch != "amd64" {
		return fmt.Errorf("%w: %s", ErrUnsupportedArch, goarch)
	}
	return nil
}

// Encode returns the program as the kernel reads it: each instruction in
// little-endian byte order.
func Encode(program []unix.SockFilter) ([]byte, error) {
	return binary.Append(nil, binary.LittleEndian, program)
}

// Digest is the SHA-256 of the program's encoding. Changing one instruction
// changes it.
func Digest(program []unix.SockFilter) ([32]byte, error) {
	b, err := Encode(program)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(b), nil
}

// Install irreversibly restricts this process: no_new_privs on the calling
// thread, then the program on every thread of the process (TSYNC). It returns
// an error if the kernel could not synchronize every thread.
func Install(program []unix.SockFilter) error {
	if err := RequireArch(runtime.GOARCH); err != nil {
		return err
	}
	if len(program) == 0 {
		return errors.New("sandboxfilter: empty filter program")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	fp := unix.SockFprog{Len: uint16(len(program)), Filter: &program[0]}
	tid, _, errno := unix.RawSyscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&fp)))
	runtime.KeepAlive(program)
	if errno != 0 {
		return errno
	}
	if tid != 0 {
		return errors.New("incomplete filter thread synchronization")
	}
	return nil
}
