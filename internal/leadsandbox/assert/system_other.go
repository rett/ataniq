//go:build !linux

package assert

import (
	"errors"
	"net/netip"
	"time"
)

// DefaultMountInfoPath is the mount table of the calling process on Linux.
const DefaultMountInfoPath = "/proc/self/mountinfo"

// HostSystem is the real System. It is implemented on Linux only: on another
// system every method fails with errors.ErrUnsupported, so every check is
// not-checked.
type HostSystem struct {
	MountInfoPath string
}

var _ System = HostSystem{}

var _ SocketSystem = HostSystem{}

func (HostSystem) Lstat(string) (FileInfo, error)           { return FileInfo{}, errors.ErrUnsupported }
func (HostSystem) ReadFile(string, int) ([]byte, error)     { return nil, errors.ErrUnsupported }
func (HostSystem) Mounts() ([]Mount, error)                 { return nil, errors.ErrUnsupported }
func (HostSystem) Environ() []string                        { return nil }
func (HostSystem) Dial(string, string, time.Duration) error { return errors.ErrUnsupported }
func (HostSystem) SendDatagram(netip.AddrPort) error        { return errors.ErrUnsupported }
func (HostSystem) VsockConnect(uint32, uint32) error        { return errors.ErrUnsupported }
func (HostSystem) LookupHost(string, time.Duration) ([]string, error) {
	return nil, errors.ErrUnsupported
}
func (HostSystem) MountID(string) (int, error) { return 0, errors.ErrUnsupported }
func (HostSystem) Identity(string) (FileIdentity, error) {
	return FileIdentity{}, errors.ErrUnsupported
}
func (HostSystem) DirEmpty(string) (bool, error) { return false, errors.ErrUnsupported }
func (HostSystem) DirNames(string, int) ([]string, error) {
	return nil, errors.ErrUnsupported
}
func (HostSystem) Writable(string) (bool, error) { return false, errors.ErrUnsupported }
func (HostSystem) RawSocket(int, int, int) error { return errors.ErrUnsupported }
func (HostSystem) Ask(netip.AddrPort, []byte, int, time.Duration) ([]byte, error) {
	return nil, errors.ErrUnsupported
}
func (HostSystem) AskSocket(string, []byte, int, time.Duration) ([]byte, error) {
	return nil, errors.ErrUnsupported
}
func (HostSystem) TIOCSTINowhere() error                 { return errors.ErrUnsupported }
func (HostSystem) Descriptors(int) ([]Descriptor, error) { return nil, errors.ErrUnsupported }
