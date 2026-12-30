package launchcommit

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
	"ataniq/internal/unitid"

	"golang.org/x/sys/unix"
)

// Only the process and gate are real. Model two independent inputs, the
// launcher's plan and its fresh, authenticated readback for the child.
type testLauncher struct {
	want   probeIdentity
	got    probeObservation
	calls  int
	onRead func(context.Context) error
}

func syntheticLauncher(t *testing.T, f Facts, pid int) *testLauncher {
	t.Helper()
	b := f.Binding
	unit, err := (unitid.Tuple{
		Authority: b.Holder.Authority, Incarnation: b.Holder.Incarnation, Role: b.Role,
		Launch: unitid.Launch{Epoch: b.Epoch, Intent: b.Intent},
	}).UnitName(unitid.Workload)
	if err != nil {
		t.Fatal(err)
	}
	parent := "/ataniq.slice/"
	if hostlayout.Current().SlicePrefix == "ataniq-dev-" {
		parent += "ataniq-dev.slice/"
	}
	slice, err := hostlayout.Current().Slice(b.Holder.Authority[:16])
	if err != nil {
		t.Fatal(err)
	}
	w := probeIdentity{
		launch: launchOf(f), pid: pid, starter: pid + 1, connector: pid + 2,
		startTicks: 103, execGeneration: 3, uid: 1001, gid: 1002,
		executable: probeFile{3, 4}, insidePath: "/ataniq/probe", digest: sum([]byte("probe")),
		boot: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", unit: unit, invocation: strings.Repeat("a", 32),
		group:      probeGroup{parent + slice + "/" + unit, probeFile{1, 2}, 0},
		namespaces: probeNamespaces{11, 12, 13, 14, 15, 16, 17, 18}, pastaNet: 17,
	}
	return &testLauncher{want: w, got: probeObservation{
		child: w, authenticated: true, supervised: true, inside: true, finalExec: true,
		children: 1, loaded: true, active: "active", unitNames: []string{unit}, membership: w.group,
	}}
}

// Only tests crossing the private return need the child's inherited IDs.
func peerLauncher(t *testing.T, f Facts, pid int) *testLauncher {
	t.Helper()
	l := syntheticLauncher(t, f, pid)
	l.want.uid, l.want.gid = uint32(os.Getuid()), uint32(os.Getgid())
	l.got.child = l.want
	return l
}

// A privileged runner must see a terminal refusal before any observation.
// Use an idle child so it also checks that no handoff reached the gate.
func unprivilegedPeer(t *testing.T) bool {
	t.Helper()
	if os.Getuid() != 0 && os.Getgid() != 0 {
		return true
	}
	x := newTrial(t)
	child := startGateProbe(t, "idle")
	l := peerLauncher(t, x.f, child.pid())
	pin, owned := l.issue(t, child.pin)
	r := reserveGate(t)
	h, err := r.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, child.gate, pin)
	if h != nil || err != deliverywire.ErrRefused || l.calls != 0 || r.take() != nil || pin.take() != nil {
		h.Close()
		t.Fatal("expected terminal refusal of zero UID or GID", err, l.calls)
	}
	requireClosed(t, owned)
	child.wait(t)
	return false
}

func (l *testLauncher) observe(ctx context.Context, pid int) (probeObservation, error) {
	l.calls++
	if pid != l.got.child.pid {
		return probeObservation{}, errors.New("unknown child")
	}
	if l.onRead != nil {
		if err := l.onRead(ctx); err != nil {
			return probeObservation{}, err
		}
	}
	return l.got, nil
}

// The only issuer. Duplicate under Control so the borrowed descriptor cannot
// be closed and recycled between selection and F_DUPFD_CLOEXEC.
func (l *testLauncher) issue(t *testing.T, source *os.File) (*FinalProbePin, *os.File) {
	t.Helper()
	raw, err := source.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var fd int
	var dupErr error
	err = raw.Control(func(n uintptr) {
		fd, dupErr = unix.FcntlInt(n, unix.F_DUPFD_CLOEXEC, 3)
	})
	if err != nil || dupErr != nil {
		t.Fatal(err, dupErr)
	}
	owned := os.NewFile(uintptr(fd), "synthetic-probe")
	p := &FinalProbePin{pending: new(atomic.Pointer[finalProbe])}
	p.pending.Store(&finalProbe{fd: owned, want: l.want, observe: l.observe})
	t.Cleanup(p.Close)
	return p, owned
}

func TestFinalProbeIdentity(t *testing.T) {
	f := newTrial(t).f
	l := syntheticLauncher(t, f, os.Getpid()+1)
	p := finalProbe{want: l.want, observe: l.observe}
	if !p.want.valid(f) || !p.check(t.Context()) {
		t.Fatal("exact identity refused")
	}
	for name, change := range map[string]func(*probeIdentity){
		"ambiguous namespaces": func(w *probeIdentity) { w.namespaces.user = w.namespaces.pid },
		"holder":               func(w *probeIdentity) { w.launch.binding.Holder.Store += "x" },
		"home":                 func(w *probeIdentity) { w.launch.binding.Home = sum(nil) },
		"binding":              func(w *probeIdentity) { w.launch.binding.BindingID += "x" },
		"role":                 func(w *probeIdentity) { w.launch.binding.Role = "other/lead" },
		"epoch":                func(w *probeIdentity) { w.launch.binding.Epoch++ },
		"intent":               func(w *probeIdentity) { w.launch.binding.Intent = strings.Repeat("a", 32) },
		"approval":             func(w *probeIdentity) { w.launch.wrapper = sum(nil) },
		"daemon nonce":         func(w *probeIdentity) { w.launch.daemonNonce = sum(nil) },
		"holder nonce":         func(w *probeIdentity) { w.launch.holderNonce = sum(nil) },
		"actual hello":         func(w *probeIdentity) { w.launch.hello = sum(nil) },
		"zero pid":             func(w *probeIdentity) { w.pid = 0 },
		"starter":              func(w *probeIdentity) { w.pid = w.starter },
		"connector":            func(w *probeIdentity) { w.pid = w.connector },
		"self":                 func(w *probeIdentity) { w.pid = os.Getpid() },
		"start":                func(w *probeIdentity) { w.startTicks = 0 },
		"generation":           func(w *probeIdentity) { w.execGeneration = 0 },
		"uid":                  func(w *probeIdentity) { w.uid = 0 },
		"gid":                  func(w *probeIdentity) { w.gid = 0 },
		"device":               func(w *probeIdentity) { w.executable.device = 0 },
		"inode":                func(w *probeIdentity) { w.executable.inode = 0 },
		"path":                 func(w *probeIdentity) { w.insidePath += "2" },
		"digest":               func(w *probeIdentity) { w.digest = strings.Repeat("0", 64) },
		"boot":                 func(w *probeIdentity) { w.boot = "00000000-0000-0000-0000-000000000000" },
		"invocation":           func(w *probeIdentity) { w.invocation = strings.Repeat("0", 32) },
		"holder unit": func(w *probeIdentity) {
			w.unit = strings.Replace(w.unit, "workload", "holder", 1)
			w.group.path = strings.Replace(w.group.path, "workload", "holder", 1)
		},
		"foreign unit":  func(w *probeIdentity) { w.unit = "ataniq-m2-" + strings.Repeat("b", 32) + "-workload.service" },
		"subgroup":      func(w *probeIdentity) { w.group.path += "/child" },
		"other slice":   func(w *probeIdentity) { w.group.path = "/other.slice/" + w.unit },
		"group id":      func(w *probeIdentity) { w.group.id.inode = 0 },
		"user ns":       func(w *probeIdentity) { w.namespaces.user = 0 },
		"mount ns":      func(w *probeIdentity) { w.namespaces.mount = 0 },
		"pid ns":        func(w *probeIdentity) { w.namespaces.pid = 0 },
		"ipc ns":        func(w *probeIdentity) { w.namespaces.ipc = 0 },
		"uts ns":        func(w *probeIdentity) { w.namespaces.uts = 0 },
		"cgroup ns":     func(w *probeIdentity) { w.namespaces.cgroup = 0 },
		"time ns":       func(w *probeIdentity) { w.namespaces.time = 0 },
		"net ns":        func(w *probeIdentity) { w.namespaces.net++ },
		"missing pasta": func(w *probeIdentity) { w.namespaces.net = 0; w.pastaNet = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			other := *l
			change(&other.got.child)
			if other.got.child.valid(f) || (&finalProbe{want: l.want, observe: other.observe}).check(t.Context()) {
				t.Fatal("accepted invalid expectation or changed observation")
			}
		})
	}
	for name, change := range map[string]func(*probeObservation){
		"alias":         func(o *probeObservation) { o.unitNames = []string{o.child.unit, "alias.service"} },
		"missing names": func(o *probeObservation) { o.unitNames = nil },
		"untrusted":     func(o *probeObservation) { o.authenticated = false },
		"orphan":        func(o *probeObservation) { o.supervised = false },
		"outside":       func(o *probeObservation) { o.inside = false },
		"not final":     func(o *probeObservation) { o.finalExec = false },
		"none":          func(o *probeObservation) { o.children = 0 },
		"ambiguous":     func(o *probeObservation) { o.children++ },
		"unloaded":      func(o *probeObservation) { o.loaded = false },
		"activating":    func(o *probeObservation) { o.active = "activating" },
		"membership":    func(o *probeObservation) { o.membership.path += "/extra" },
		"replacement":   func(o *probeObservation) { o.membership.id.inode++ },
	} {
		other := *l
		change(&other.got)
		if (&finalProbe{want: l.want, observe: other.observe}).check(t.Context()) {
			t.Fatal("accepted incomplete observation", name)
		}
	}
}

func TestFinalProbeOwnership(t *testing.T) {
	for _, p := range []*FinalProbePin{nil, {}} {
		p.Close()
		if p.take() != nil {
			t.Fatal("empty pin claimed")
		}
	}
	// A pipe suffices to test duplicate ownership without a transport.
	source, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	defer writer.Close()
	l := syntheticLauncher(t, newTrial(t).f, os.Getpid()+1)
	for _, raceClose := range []bool{false, true} {
		pin, fd := l.issue(t, source)
		flags, err := unix.FcntlInt(fd.Fd(), unix.F_GETFD, 0)
		if err != nil || flags != unix.FD_CLOEXEC || fd.Fd() == source.Fd() {
			t.Fatal("not an independent CLOEXEC descriptor")
		}
		var wg sync.WaitGroup
		var wins atomic.Int32
		for i := range 16 {
			alias := *pin
			wg.Go(func() {
				if raceClose && i%2 == 0 {
					alias.Close()
				} else if p := alias.take(); p != nil {
					wins.Add(1)
					p.fd.Close()
				}
			})
		}
		wg.Wait()
		if wins.Load() > 1 || !raceClose && wins.Load() != 1 || pin.take() != nil {
			t.Fatal("pin reused or lost")
		}
		requireClosed(t, fd)
		if _, err := source.Stat(); err != nil {
			t.Fatal("closed borrowed descriptor", err)
		}
	}
}

func TestFinalProbeExitDuringObservation(t *testing.T) {
	x := newTrial(t)
	r := reserveGate(t)
	child := startGateProbe(t, "idle")
	l := syntheticLauncher(t, x.f, child.pid())
	l.onRead = func(context.Context) error {
		child.gate.Close()
		if err := child.cmd.Wait(); err != nil {
			t.Error("idle child failed", err)
			return err
		}
		return nil // even a matching readback is stale now
	}
	pin, owned := l.issue(t, child.pin)
	h, err := r.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, child.gate, pin)
	if h != nil || err != evidencelink.ErrLink || l.calls != 1 {
		h.Close()
		t.Fatal("process exit missed", err, l.calls)
	}
	requireClosed(t, owned)
}

func TestFinalProbeBindRace(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	x := newTrial(t)
	child := startGateProbe(t, "success")
	l := peerLauncher(t, x.f, child.pid())
	pin, owned := l.issue(t, child.pin)
	child.pin.Close()
	wins := make(chan *DeliveryExchange, 8)
	var wg sync.WaitGroup
	ack := x.agreement()
	for range 8 {
		r := reserveGate(t)
		alias := *pin
		wg.Go(func() {
			h, err := r.Bind(t.Context(), ack, x.c, x.f, x.secret, child.gate, &alias)
			if err == nil {
				wins <- h
			} else if err != deliverywire.ErrRefused {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 || l.calls != 1 {
		for h := range wins {
			h.Close()
		}
		t.Fatal("pin must bind exactly once")
	}
	requireClosed(t, owned)
	h := <-wins
	defer h.Close()
	line := make([]byte, len(processReport("success")))
	if _, err := io.ReadFull(child.gate, line); err != nil {
		t.Fatal(err)
	}
	got, err := h.Exchange(t.Context(), line)
	if err != nil || got != (delivery.Evidence{Files: 6, Folders: 1, Stores: 1, Bytes: 17}) || l.calls != 2 {
		t.Fatal("winning pin failed exchange", err, l.calls)
	}
	if _, err := child.gate.Write(gateRelease(t, line)); err != nil {
		t.Fatal(err)
	}
	child.wait(t)
}

func TestFinalProbeRecheck(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	for _, mode := range []string{"exec", "image", "digest", "uid", "gid", "invocation", "boot", "cgroup", "mount", "net", "supervision", "error", "cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			r := reserveGate(t)
			child := startGateProbe(t, "recheck")
			l := peerLauncher(t, x.f, child.pid())
			pin, owned := l.issue(t, child.pin)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h, err := r.Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, child.gate, pin)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			requireClosed(t, owned)
			child.pin.Close()
			line := make([]byte, len(processReport("recheck")))
			if _, err := io.ReadFull(child.gate, line); err != nil {
				t.Fatal(err)
			}
			// The very same process returns the private pair. Only the
			// launcher's second observation can reveal the change.
			o := &l.got.child
			switch mode {
			case "exec":
				o.execGeneration++
			case "image":
				o.executable.inode++
			case "digest":
				o.digest = sum(nil)
			case "uid":
				o.uid++
			case "gid":
				o.gid++
			case "invocation":
				o.invocation = strings.Repeat("b", 32)
			case "boot":
				o.boot = "bbbbbbbb-bbbb-cccc-dddd-eeeeeeeeeeee"
			case "cgroup":
				o.group.id.inode++
				l.got.membership = o.group
			case "mount":
				o.namespaces.mount++
			case "net":
				o.namespaces.net++
				o.pastaNet++
			case "supervision":
				l.got.supervised = false
			case "error":
				l.onRead = func(context.Context) error { return errors.New("lost observation") }
			case "cancel":
				l.onRead = func(context.Context) error { cancel(); return nil }
			case "close":
				copyH := *h
				l.onRead = func(context.Context) error { copyH.Close(); return nil }
			}
			got, err := h.Exchange(ctx, line)
			want := evidencelink.ErrLink
			if mode == "cancel" || mode == "close" {
				want = context.Canceled
			}
			if err != want || got != (delivery.Evidence{}) || l.calls != 2 {
				t.Fatal("missing final refusal", err, l.calls)
			}
			if _, err := h.Exchange(t.Context(), line); err != deliverywire.ErrRefused {
				t.Fatal("replayed exchange", err)
			}
			child.wait(t) // checks EOF without one bootstrap byte
		})
	}
}
