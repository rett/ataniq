// Package servecheck holds the checks that every program which serves one
// connection for a lead's account makes before it does its own work: the
// account, the connection, the reading of the caller's bytes with a deadline,
// the entries of the view's folders and the network. exchangeserve and
// mailboxserve use it. What each of them expects of its own view is stated in
// that package and not here.
//
// The package imports net for one purpose, the list of the network
// interfaces. It opens no connection and starts no program.
package servecheck

import (
	"errors"
	"io"
	"net"
	"os"
	"slices"
)

// RootNames are the entries of the root folder of a serving view, sorted:
// /usr with its links, a small /dev, and ataniq, which holds what is served.
// So /proc, /etc, /home, /run and /tmp are shown absent.
func RootNames() []string { return []string{"ataniq", "bin", "dev", "lib", "lib64", "usr"} }

// Owns reports whether euid is an account other than root that owns the
// folder dir, which must be a real folder.
func Owns(euid int, dir string) bool {
	if euid <= 0 {
		return false
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	owner, ok := ownerUID(fi)
	return ok && int64(owner) == int64(euid)
}

// HoldsExactly reports whether the folder dir, which must be a real folder,
// holds exactly the entries names (sorted).
func HoldsExactly(dir string, names []string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	// One more than expected is enough to refuse.
	got, err := f.Readdirnames(len(names) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	slices.Sort(got)
	return slices.Equal(got, names)
}

// ErrNetwork is the refusal of [LoopbackOnly].
var ErrNetwork = errors.New("servecheck: a network interface that is not loopback")

// LoopbackOnly checks that every interface of the list is a loopback device.
// A nil list means the system's own. A list that cannot be read is a refusal.
func LoopbackOnly(list func() ([]net.Interface, error)) error {
	if list == nil {
		list = net.Interfaces
	}
	ifs, err := list()
	if err != nil {
		return ErrNetwork
	}
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback == 0 {
			return ErrNetwork
		}
	}
	return nil
}
