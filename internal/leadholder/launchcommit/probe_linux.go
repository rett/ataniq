package launchcommit

import (
	"context"
	"os"
	"strings"
	"sync/atomic"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/pidfd"
	"ataniq/internal/unitid"
)

// FinalProbePin owns a close-on-exec process pidfd duplicate. Copies share
// one Bind or Close. Only tests issue pins. There is no live trust source.
//
// A real issuer would need fresh, authenticated supervision through final
// exec, independent of the connector, candidate, gate and probe report. It
// must pin the expected image and launch before accepting observations,
// track exactly one inside child and every exec, and independently establish
// the final namespaces (including pasta's net namespace) and unit invocation.
// A pidfd survives exec. Even a fresh observation cannot exclude changes
// after the check. Confinement must prevent further exec, migration, credential
// or namespace changes and descriptor escape through measurement and release.
type FinalProbePin struct {
	pending *atomic.Pointer[finalProbe]
}

func (p *FinalProbePin) take() *finalProbe {
	if p == nil || p.pending == nil {
		return nil
	}
	return p.pending.Swap(nil)
}

// Close abandons an unused pin. A winning Bind owns cleanup.
func (p *FinalProbePin) Close() {
	p.take().close()
}

type finalProbe struct {
	fd   *os.File
	want probeIdentity
	// Read fresh authenticated supervision evidence for the pinned PID.
	// Never fill gaps from want. Honor cancellation and the deadline.
	// A late observer may outlive the attempt. It must own its inputs
	// independently of the pidfd and transport.
	observe func(context.Context, int) (probeObservation, error)
}

func (p *finalProbe) usable() bool { return p != nil && p.fd != nil && p.observe != nil }

func (p *finalProbe) close() {
	if p != nil {
		p.fd.Close()
	}
}

type probeLaunch struct {
	binding                                  wire.LaunchBinding
	wrapper, daemonNonce, holderNonce, hello string
}

func launchOf(f Facts) probeLaunch {
	return probeLaunch{f.Binding, f.ApprovedSHA256, f.DaemonNonce, f.HolderNonce, f.ActualHelloSHA256}
}

type probeFile struct {
	device, inode uint64
}

type probeGroup struct {
	path  string
	id    probeFile
	owner uint32
}

// nsfs inode numbers on the authenticated boot.
type probeNamespaces struct {
	user, mount, pid, ipc, uts, cgroup, net, time uint64
}

type probeIdentity struct {
	launch                     probeLaunch
	pid, starter, connector    int
	startTicks, execGeneration uint64
	uid, gid                   uint32 // holder's view
	executable                 probeFile
	insidePath, digest         string
	boot, unit, invocation     string
	group                      probeGroup
	namespaces                 probeNamespaces
	pastaNet                   uint64
}

type probeObservation struct {
	// Supervision must attest the lineage from the recorded workload
	// starter through the connector to the unique final inside exec.
	child                                        probeIdentity
	authenticated, supervised, inside, finalExec bool
	children                                     int
	loaded                                       bool
	active                                       string
	unitNames                                    []string
	// Independent process membership must match the unit's control group.
	membership probeGroup
}

func (p *finalProbe) check(ctx context.Context) bool {
	if contextError(ctx) != nil {
		return false
	}
	// Never hold the transport open waiting for a delayed observation.
	// Only the caller can accept a result, and only while still live.
	result := make(chan bool, 1)
	go func() {
		got, err := p.observe(ctx, p.want.pid)
		result <- p.matches(got, err)
	}()
	select {
	case <-ctx.Done():
		return false
	case ok := <-result:
		return ok && contextError(ctx) == nil
	}
}

func (p *finalProbe) matches(got probeObservation, err error) bool {
	return err == nil && got.authenticated && got.supervised && got.inside && got.finalExec &&
		got.children == 1 && got.loaded && got.active == "active" &&
		len(got.unitNames) == 1 && got.unitNames[0] == p.want.unit &&
		got.child == p.want && got.membership == p.want.group
}

func nonzeroHex(s string, size int) bool {
	return len(s) == size && strings.Trim(s, "0") != "" && strings.Trim(s, "0123456789abcdef") == ""
}

func validPID(pid int) bool { return pid > 0 && int(int32(pid)) == pid }

func (w probeIdentity) valid(f Facts) bool {
	l := w.launch
	b := l.binding
	if l != launchOf(f) || b.Validate() != nil || !nonzeroHex(b.Home, 64) ||
		!nonzeroHex(b.Holder.Authority, 64) || !nonzeroHex(b.Holder.Incarnation, 32) ||
		!nonzeroHex(b.Intent, 32) || !nonzeroHex(l.wrapper, 64) || !nonzeroHex(l.hello, 64) ||
		!nonzeroHex(l.daemonNonce, 64) || !nonzeroHex(l.holderNonce, 64) || l.daemonNonce == l.holderNonce {
		return false
	}
	if !validPID(w.pid) || !validPID(w.starter) || !validPID(w.connector) ||
		w.pid == w.starter || w.pid == w.connector || w.pid == os.Getpid() ||
		w.startTicks == 0 || w.execGeneration == 0 || w.uid == 0 || w.gid == 0 ||
		w.uid == ^uint32(0) || w.gid == ^uint32(0) || w.insidePath != profile.ProbeInside ||
		w.executable.device == 0 || w.executable.inode == 0 || !nonzeroHex(w.digest, 64) {
		return false
	}
	ns := w.namespaces
	if ns.net != w.pastaNet {
		return false
	}
	seen := make(map[uint64]bool)
	for _, inode := range [...]uint64{ns.user, ns.mount, ns.pid, ns.ipc, ns.uts, ns.cgroup, ns.time, ns.net} {
		if inode == 0 || seen[inode] {
			return false
		}
		seen[inode] = true
	}
	tuple := unitid.Tuple{
		Authority: b.Holder.Authority, Incarnation: b.Holder.Incarnation,
		Role: b.Role, Launch: unitid.Launch{Epoch: b.Epoch, Intent: b.Intent},
	}
	unit, err := tuple.UnitName(unitid.Workload)
	if err != nil || w.unit != unit || !pidfd.ValidBoot(w.boot) ||
		w.boot == "00000000-0000-0000-0000-000000000000" || !nonzeroHex(w.invocation, 32) {
		return false
	}
	slice, err := hostlayout.Current().Slice(b.Holder.Authority[:16])
	return err == nil && w.group.path == slicePath(slice)+"/"+unit &&
		w.group.id.device != 0 && w.group.id.inode != 0 && w.group.owner != ^uint32(0)
}

// Each hyphen in the instance slice introduces a parent slice.
func slicePath(slice string) string {
	var path string
	for i, c := range slice {
		if c == '-' {
			path += "/" + slice[:i] + ".slice"
		}
	}
	return path + "/" + slice
}
