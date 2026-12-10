// Package hookport serves the holder's per-intent observation socket on Linux.
// Admission checks the connecting process's uid, cgroup and liveness before
// reading. It always refuses a process whose main thread has exited, even
// when other threads remain alive. The port refuses peers with more than
// 4096 threads to bound the task walk per connection. Any admitted peer
// can forge events or pass on its connection.
//
// Two rules choose which peer is admitted. The scratch rule admits the
// holder's own uid in the holder's unit or below it. The managed rule admits
// only the project's workload uid whose leader and every thread are in
// exactly this launch's workload unit, and it listens only in the
// launcher's hook folder (holder-owned, the workload's group, mode 2750,
// inside a launcher-owned parent), where hook.sock and start.sock have mode
// 0660. Both rules read the cgroup path in the holder's cgroup namespace.
//
// The holder's seccomp filter denies process_vm_readv and process_vm_writev.
// It cannot filter the pathname /proc/<pid>/mem. The holder can still read
// or write memory through that file where ptrace permissions, including the
// host's Yama policy, allow it. The filter also leaves perf_event_open,
// kcmp and signals to same-uid processes subject to host access controls.
//
// The holder makes no datagram or packet socket (L2): the port and its
// identity probe are stream sockets, and Listen and ListenManaged, which make
// them, are called before InstallFilter, which denies socket and connect.
//
// Snapshot.Bound is the first session the port saw (L6). Any admitted process
// can claim that first binding (HP-9), so it is never the agent's session and
// nothing may read it as one.
//
// A scratch holder opens its port with OpenScratch, on its own control group
// (L4, SelfGroup), and ends it with the Attempt's Invalidate.
package hookport

import (
	"errors"
	"net"
	"os"
	"path"
	"strings"

	"ataniq/internal/peeradmit"
)

// The peer evidence and the admission walk are peeradmit's, which the render
// broker's gate socket shares. PeerReader and KernelPeers keep their names.
type (
	PeerReader  = peeradmit.Reader
	KernelPeers = peeradmit.Kernel
)

// ControlGroup extracts the path from exactly one bounded unified-hierarchy record.
func ControlGroup(record []byte) (string, error) { return peeradmit.ControlGroup(record) }

// admit is the scratch rule: the holder's own uid, in ref or below it.
func admit(c net.Conn, p PeerReader, ref string) error {
	return peeradmit.Walk(c, p, peeradmit.Rule{UID: uint32(os.Geteuid()), Ref: ref})
}

const (
	workloadPrefix = "ataniq-m2-"
	workloadSuffix = "-workload.service"
	stemHex        = 32
)

// Managed is the one peer and the one folder of a managed launch. The holder
// derives Unit from the signed launch record; this package only checks its
// form and never derives it.
type Managed struct {
	UID  uint32 // the project's workload user
	GID  uint32 // the project's workload group: the hook folder's group
	Unit string // cgroup path of this launch's workload unit
}

func lowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Stem returns "ataniq-m2-<32 hex>", the name both units of the launch share,
// or "" when Unit's last element is not a workload unit name.
func (m Managed) Stem() string {
	leaf := path.Base(m.Unit)
	mid, ok := strings.CutPrefix(leaf, workloadPrefix)
	if !ok {
		return ""
	}
	hex, ok := strings.CutSuffix(mid, workloadSuffix)
	if !ok || len(hex) != stemHex || !lowerHex(hex) {
		return ""
	}
	return workloadPrefix + hex
}

// Validate refuses a workload that is root or the holder, a missing group
// and a unit that is not a workload unit directly inside a slice.
func (m Managed) Validate() error {
	switch {
	case m.UID == 0:
		return errors.New("hookport: managed workload uid is root")
	case m.UID == uint32(os.Geteuid()):
		return errors.New("hookport: managed workload uid is the holder's own")
	case m.GID == 0:
		return errors.New("hookport: managed workload gid is root")
	case !peeradmit.ValidGroup(m.Unit) || m.Unit == "/":
		return errors.New("hookport: managed unit is not a clean cgroup path")
	case m.Stem() == "":
		return errors.New("hookport: managed unit is not a workload unit")
	}
	slice := path.Dir(m.Unit)
	if slice == "/" || !strings.HasSuffix(path.Base(slice), ".slice") || path.Base(slice) == ".slice" {
		return errors.New("hookport: managed unit is not inside a slice")
	}
	return nil
}

func (m Managed) rule() peeradmit.Rule { return peeradmit.Rule{UID: m.UID, Ref: m.Unit, Exact: true} }

// AdmitManaged is the managed admission: the workload uid and exactly the
// launch's workload unit, for the leader and every thread. A nil p selects
// the kernel. It reads nothing from c and does not close it. The port and the
// start socket's server share it, so both reach one decision on one evidence.
func AdmitManaged(c net.Conn, p PeerReader, m Managed) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if p == nil {
		p = KernelPeers{}
	}
	return peeradmit.Walk(c, p, m.rule())
}
