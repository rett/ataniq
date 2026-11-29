//go:build linux && !amd64

package sandboxfilter

import "golang.org/x/sys/unix"

// RendererProgram is not available: the program is for the x86-64 syscall
// table only.
func RendererProgram(pid int) ([]unix.SockFilter, error) {
	return nil, ErrUnsupportedArch
}
