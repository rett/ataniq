package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"ataniq/internal/authorityhost/netproof"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadunit"
)

// The network limit of a workload (see "The network limit" in the package
// documentation): the lists its unit is started with, and the proof on the
// running unit after the start.

// networkPolicy is the network policy of every workload the launcher starts.
// Nothing in a request, a file or the configuration names another one. It
// follows the managed policy: the switch of managed starts to another policy
// changes sandboxnet.ManagedPolicy alone, and this line with it.
const networkPolicy = sandboxnet.ManagedPolicy

// maxHostAddrs is the most addresses of the host a workload's deny list gets
// after the policy's own prefixes.
const maxHostAddrs = 64

// hostLoopback is the loopback network. The launcher never adds one of its
// addresses from the host's: pasta, in the same unit, reaches the host's service
// there that the policy's way out goes through. A policy may deny it by itself:
// provider-only/1 denies all of it except the allowed 127.0.0.1/32.
var hostLoopback = netip.MustParsePrefix("127.0.0.0/8")

// ReadHostAddrs reads the addresses of the host's interfaces. It is the
// production [Config.HostAddrs].
func ReadHostAddrs() ([]netip.Addr, error) {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("launcher: the host's addresses: %w", err)
	}
	return interfaceAddrs(list)
}

// interfaceAddrs is the addresses of a list of interface addresses; one entry
// it cannot read is an error, never left out.
func interfaceAddrs(list []net.Addr) ([]netip.Addr, error) {
	out := make([]netip.Addr, 0, len(list))
	for _, a := range list {
		n, ok := a.(*net.IPNet)
		if !ok || n == nil {
			return nil, errors.New("launcher: an interface address is not an address with a mask")
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			return nil, errors.New("launcher: an interface address does not parse")
		}
		out = append(out, ip)
	}
	return out, nil
}

// workloadNetwork is the network limit under policy of a workload that starts
// on a host with these addresses, and how many of them it adds: the policy's
// deny lists as they are, then each IPv4 address of the host as one /32, sorted
// and without repeats, and the policy's allow list. An address of the loopback
// network and one the policy denies already are not added. An IPv6 address is
// not either: a policy of managed starts denies all of IPv6. An error says
// which rule failed.
//
// The addresses are those of the moment. One the host gets after the start is
// not denied to a workload that already runs.
func workloadNetwork(policy sandboxnet.Policy, host []netip.Addr) (*leadunit.Network, int, error) {
	if len(host) == 0 {
		return nil, 0, errors.New("the host names no address")
	}
	deny := append(policy.DenyIPv4(), policy.DenyIPv6()...)
	var own []netip.Prefix
	for _, a := range host {
		if !a.IsValid() {
			return nil, 0, errors.New("an address of the host does not parse")
		}
		a = a.Unmap()
		if !a.Is4() || hostLoopback.Contains(a) || slices.ContainsFunc(deny, func(p netip.Prefix) bool { return p.Contains(a) }) {
			continue
		}
		own = append(own, netip.PrefixFrom(a, a.BitLen()))
	}
	slices.SortFunc(own, netip.Prefix.Compare)
	own = slices.Compact(own)
	if len(own) > maxHostAddrs {
		return nil, 0, fmt.Errorf("the host has more than %d addresses to deny", maxHostAddrs)
	}
	return &leadunit.Network{Deny: append(deny, own...), Allow: policy.Allow()}, len(own), nil
}

// hostNetwork reads the host's addresses, once, and returns the network limit
// of the workload about to start, with the number of addresses added. Any
// failure is unavailable: nothing was sent, and the same launch can start its
// workload once the addresses can be read.
func (rc *reqCtx) hostNetwork() (*leadunit.Network, int, *Refusal) {
	unread := refuse(brokerwire.CodeUnavailable, "the host's addresses cannot be read")
	if rc.cfg.HostAddrs == nil {
		return nil, 0, unread
	}
	host, err := rc.cfg.HostAddrs()
	if err != nil {
		return nil, 0, unread
	}
	policy, err := sandboxnet.LookupPolicy(networkPolicy)
	if err != nil {
		return nil, 0, refuse(brokerwire.CodeUnavailable, "the network policy is not known")
	}
	n, added, err := workloadNetwork(policy, host)
	if err != nil {
		return nil, 0, refuse(brokerwire.CodeUnavailable, "%s", err)
	}
	return n, added, nil
}

// networkBudget bounds the wait for a started workload to run and the proof of
// its network limit together, and networkPoll is the time between two
// inspections of the wait. A test shortens them.
var (
	networkBudget = 10 * time.Second
	networkPoll   = 50 * time.Millisecond
)

// maxNetworkReason bounds the reason in the journal line of a failed proof.
const maxNetworkReason = 512

// endedEarly is the reason when the unit is gone before the proof. A starter
// that refuses early ends the unit this way, so it is no finding on the limit.
const endedEarly = "the unit ended before the proof, which says nothing about the network limit"

// networkWait proves the network limit of a workload that was started. The
// server runs it outside its mutex, before it writes the reply. It holds only
// values that were fixed before the mutex was released: it reads neither the
// consumed record nor the trust root and writes nothing but its journal line.
//
// A failure is start-lost, whatever it was: the unit was sent, and the daemon
// would read unavailable or unbound as a start that was not. The launcher
// signals nothing. The daemon does not adopt a unit whose start was lost: it
// stores the start as unknown (internal/leadlifecycle) and closes the launch by
// fence, signal and proof of emptiness (internal/leaddaemon). The holder
// releases the agent only in answer to a poll that comes after the OK, so no
// agent runs under a limit that is not proven.
type networkWait struct {
	units   Units
	prove   func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error)
	journal io.Writer
	// spec is the spec that was sent, without its descriptors, which are
	// closed.
	spec leadunit.Spec
	// invocation and group are the ones of the first observation.
	invocation string
	group      string
	// added is how many addresses of the host the deny list holds.
	added int
}

// networkWait is the continuation of a workload's start that answered OK with
// this state.
func (rc *reqCtx) networkWait(spec leadunit.Spec, state leadunit.State, added int) *networkWait {
	spec.Stdio = nil
	return &networkWait{units: rc.cfg.Units, prove: rc.cfg.NetProof, journal: rc.s.journal, spec: spec,
		invocation: state.InvocationID, group: state.ControlGroup, added: added}
}

// run waits until the unit runs, proves its limit and writes the one journal
// line. It returns nil only for a passed proof of the observed unit.
func (w *networkWait) run(ctx context.Context) *Refusal {
	ctx, cancel := context.WithTimeout(ctx, networkBudget)
	defer cancel()
	err := w.running(ctx)
	if err == nil {
		err = w.proven(ctx)
	}
	// The daemon keeps only the code, so the journal is where the reason
	// stays. The line does not list the host's addresses.
	subject := fmt.Sprintf("unit %s policy %s host addresses added %d", w.spec.Unit, networkPolicy, w.added)
	if err != nil {
		fmt.Fprintf(w.journal, "ataniq-launcher: network limit not proven: %s: %s\n", subject, printable(err.Error(), maxNetworkReason))
		return refuse(brokerwire.CodeStartLost, "the network limit is not proven: %s", err)
	}
	fmt.Fprintf(w.journal, "ataniq-launcher: network limit proven: %s\n", subject)
	return nil
}

// running inspects the unit, at once and then every networkPoll, until it is
// active with a main process: the start call returns while the unit may still
// be activating, and the proof needs a running main process. Anything but a
// unit of the launch, of the observed invocation, on its way there ends it.
func (w *networkWait) running(ctx context.Context) error {
	tick := time.NewTicker(networkPoll)
	defer tick.Stop()
	for {
		st, err := w.units.Inspect(ctx, w.spec.Unit)
		switch {
		case ctx.Err() != nil:
			return overBudget(ctx)
		case err != nil:
			return errors.New("the unit cannot be inspected")
		case !st.Loaded:
			return errors.New(endedEarly)
		case leadunit.MatchBound(w.spec, st, nil) != nil:
			return errors.New("the unit is not shown to be the unit of the launch")
		case st.InvocationID != w.invocation:
			return errors.New("the unit has another invocation than the observed one")
		case st.Active == leadunit.ActiveActive && st.MainPID > 0:
			return nil
		case st.Active != leadunit.ActiveActive && st.Active != leadunit.ActiveActivating:
			return errors.New(endedEarly)
		}
		select {
		case <-ctx.Done():
			return overBudget(ctx)
		case <-tick.C:
		}
	}
}

// proven runs the proof with the lists that were sent and holds it to the
// observed unit. A proof that passes only after the budget is refused.
func (w *networkWait) proven(ctx context.Context) error {
	got, err := w.prove(ctx, w.spec.Unit, *w.spec.Network)
	switch {
	case err != nil:
		return err
	case got.InvocationID != w.invocation:
		return errors.New("the proof is of another invocation than the observed one")
	case got.ControlGroup != w.group:
		return errors.New("the proof is of another control group than the observed one")
	case ctx.Err() != nil:
		return overBudget(ctx)
	}
	return nil
}

// overBudget says why ctx ended.
func overBudget(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("the unit was not running and proven in time")
	}
	return errors.New("the launcher is stopping")
}

// printable makes s one line of at most limit bytes of printable ASCII; any
// other byte becomes '?', as in a refusal's detail (brokerwire.Detail). A reason
// can hold the text of another program's error, which nothing has escaped.
func printable(s string, limit int) string {
	b := []byte(s[:min(len(s), limit)])
	for i, c := range b {
		if c < 0x20 || c >= 0x7f {
			b[i] = '?'
		}
	}
	return string(b)
}

// ProveNetwork proves the network limit of a running unit of this host with
// systemctl show, /proc and the kernel's own list of the attached programs
// (internal/authorityhost/netproof). It is the production [Config.NetProof] and
// needs root.
func ProveNetwork(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error) {
	// No deadline is the zero time, which netproof reads as none.
	deadline, _ := ctx.Deadline()
	return proveNetworkOf(netproof.System{Deadline: deadline}, unit, want)
}

// proveNetworkOf is the proof over a source of the host's facts. Its error is
// netproof's reason without the package's fixed beginning.
func proveNetworkOf(src netproof.Source, unit string, want leadunit.Network) (NetworkProof, error) {
	p, err := netproof.ProveLists(src, unit, netproof.Lists{Deny: want.Deny, Allow: want.Allow})
	if err != nil {
		return NetworkProof{}, errors.New(strings.TrimPrefix(err.Error(), netproof.ErrRefused.Error()+": "))
	}
	return NetworkProof{InvocationID: p.InvocationID, ControlGroup: p.ControlGroup}, nil
}
