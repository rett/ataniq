package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path"
	"syscall"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
)

// Clock is the launcher's view of the boot and of CLOCK_BOOTTIME.
type Clock interface {
	// BootID returns the identity of the current boot.
	BootID() (string, error)
	// Boottime returns CLOCK_BOOTTIME in nanoseconds.
	Boottime() (uint64, error)
}

// Units is what the launcher needs of the system manager: the four calls of a
// leadunit.Manager, with an Inspect that returns the whole State, the system
// fields included (Names, Transient, FragmentPath, SourcePath, DropInPaths,
// Slice and User). Production is [NewSystemUnits]; tests use a *leadunit.Fake.
type Units interface {
	Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error)
	Inspect(ctx context.Context, unit string) (leadunit.State, error)
	Signal(ctx context.Context, st leadunit.State, sig syscall.Signal) error
	Empty(ctx context.Context, st leadunit.State) (bool, error)
}

// ErrGoFilePresent is returned by [GoFiles.Place] for a name whose go-file
// exists already.
var ErrGoFilePresent = errors.New("launcher: go-file already present")

// GoFiles is the store of single-shot go-files, one per unit name. The disk
// store is the default; a test uses one that also changes a fake manager's set.
type GoFiles interface {
	// Place makes the go-file of name, owned by root, mode 0644, durable. It
	// returns an error wrapping [ErrGoFilePresent] when one exists.
	Place(name string) error
	// Remove removes the go-file of name. It is idempotent.
	Remove(name string) error
	// Present reports whether the go-file of name exists.
	Present(name string) (bool, error)
	// Path returns the path of the go-file of name, the one a unit's start
	// condition names.
	Path(name string) string
}

// NetworkProof names the unit a passed [Config.NetProof] was about: the
// invocation and the control group that were read.
type NetworkProof struct {
	InvocationID string
	ControlGroup string
}

// Config configures a [Server] and [Settle]. Root and Layout are the only
// source of a host path: every path the launcher reads, writes or hands to the
// manager is Root joined with a path of Layout.
type Config struct {
	// Root is "/" in production. A test uses its own folder.
	Root string
	// Layout is hostlayout.Current() in production.
	Layout hostlayout.Layout
	// Mode is hostlayout.Mode in production: "release" or "devlaunch".
	Mode string
	// Units is the manager of the system units.
	Units Units
	// Peers reads the peer of a connection before any byte of it.
	Peers peercred.Reader
	// PeerExe opens the executable of a peer. Production opens
	// /proc/PID/exe of the peer and checks that its pidfd still names a live
	// process; a test returns a fixture file.
	PeerExe func(peercred.Peer) (*os.File, error)
	// Clock is the boot and boottime clock.
	Clock Clock
	// PTY opens a pseudo-terminal pair. Production opens /dev/ptmx; a test
	// returns the two ends of a pipe.
	PTY func() (master, slave *os.File, err error)
	// Chown changes the owner of an open file. Production is f.Chown; a test
	// records the calls and changes nothing.
	Chown func(f *os.File, uid, gid int) error
	// GoFiles is the go-file store; nil means the disk store.
	GoFiles GoFiles
	// Activation reads the installed managed activation record: the command
	// passes the activation package's loader, which verifies the record's
	// signature against the root-owned pin itself; a test passes a function
	// returning a State it built. It is called exactly once by each start-holder and start-workload
	// and by nothing else, so a stop never consults it. A nil reader refuses
	// every start with activation-off.
	Activation func() activation.State
	// PtraceScope reads the bytes of the kernel's ptrace floor,
	// kernel.yama.ptrace_scope. Production is [ReadPtraceScope], which New
	// fills in for a nil one; a test returns the bytes it chose. It is called
	// once by each start-holder and start-workload, in root's policy right
	// before VsockMode, and by nothing else.
	PtraceScope func() ([]byte, error)
	// VsockMode reads the bytes of the host's vsock mode for new network
	// namespaces, net.vsock.child_ns_mode. Production is [ReadVsockMode],
	// which New fills in for a nil one; a test returns the bytes it chose. It
	// is called once by each start-holder and start-workload, in root's
	// policy right after PtraceScope, and by nothing else: no stop depends on
	// it.
	VsockMode func() ([]byte, error)
	// UnprivPortStart reads the bytes of the host's lowest port that an
	// unprivileged account cannot bind, net.ipv4.ip_unprivileged_port_start.
	// Production is [ReadUnprivPortStart], which New fills in for a nil one; a
	// test returns the bytes it chose. Under a network policy with an egress
	// proxy it is called once by each start-holder and start-workload, as the
	// last check of root's policy, and by nothing else: no stop depends on it.
	// Under a policy without a proxy nothing calls it.
	UnprivPortStart func() ([]byte, error)
	// HostAddrs reads the host's own addresses, which a workload is denied
	// beside the prefixes of the network policy. Production is
	// [ReadHostAddrs], which New fills in for a nil one; a test returns the
	// addresses it chose. It is called once by each start-workload, as its
	// last check, and by nothing else: no stop needs the host's addresses.
	HostAddrs func() ([]netip.Addr, error)
	// NetProof proves that the running unit has exactly the network limit and
	// that the kernel holds its filter, and names the invocation and the
	// control group it proved. It must end by the deadline of ctx. Production
	// is [ProveNetwork], which New fills in for a nil one; a test returns what
	// it chose. It is called once after each start of a workload that is
	// running, outside the server's mutex, and by nothing else.
	NetProof func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error)
	// SelfSHA256 is the SHA-256 (64 lower hex digits) of the launcher's own
	// running executable, which the command takes from the descriptor of its
	// own tag check. An empty or malformed value is not a New failure (the
	// stops must work); it refuses every start with build-mismatch.
	SelfSHA256 string
}

// ErrConfig is returned by [New] and [Settle] for a Config that is not fit.
var ErrConfig = errors.New("launcher: invalid configuration")

// check validates the Config members both entry points need and fills the
// defaults that do not need the host (the disk go-file store, the file Chown).
func (c *Config) check() error {
	if !path.IsAbs(c.Root) || path.Clean(c.Root) != c.Root {
		return fmt.Errorf("%w: Root is not an absolute clean path", ErrConfig)
	}
	if c.Mode != modeRelease && c.Mode != modeDevLaunch {
		return fmt.Errorf("%w: Mode is not release or devlaunch", ErrConfig)
	}
	l := c.Layout
	for name, p := range map[string]string{
		"LibDir": l.LibDir, "ConfigDir": l.ConfigDir, "LauncherDigests": l.LauncherDigests,
		"LauncherInstances": l.LauncherInstances, "LauncherProjects": l.LauncherProjects,
		"LauncherState": l.LauncherState, "LauncherRun": l.LauncherRun, "InstanceRun": l.InstanceRun,
	} {
		if !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
			return fmt.Errorf("%w: Layout.%s is not an absolute clean path", ErrConfig, name)
		}
	}
	for name, v := range map[string]string{
		"HolderExe": l.HolderExe, "ProbeExe": l.ProbeExe, "UnitPrefix": l.UnitPrefix, "HolderUserPrefix": l.HolderUserPrefix,
		"WorkloadUserPrefix": l.WorkloadUserPrefix, "SlicePrefix": l.SlicePrefix,
	} {
		if v == "" {
			return fmt.Errorf("%w: Layout.%s is empty", ErrConfig, name)
		}
	}
	if c.Clock == nil {
		return fmt.Errorf("%w: Clock is nil", ErrConfig)
	}
	return nil
}

// hostPath returns Root joined with a path of the layout.
func (c *Config) hostPath(layoutPath string, rel ...string) string {
	return path.Join(append([]string{c.Root, layoutPath}, rel...)...)
}
