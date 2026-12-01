package hookport

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	managedHex      = "0123456789abcdef0123456789abcdef"
	managedOtherHex = "fedcba9876543210fedcba9876543210"
	managedSlice    = "/ataniq-0123456789abcdef.slice"
)

func managedUnit(hex string) string {
	return managedSlice + "/ataniq-m2-" + hex + "-workload.service"
}

func managedFixture() Managed {
	return Managed{UID: uint32(os.Geteuid()) + 5, GID: uint32(os.Getegid()), Unit: managedUnit(managedHex)}
}

// managedPeers returns a peer that is the workload in its unit, on the leader
// and on the worker thread.
func managedPeers(t *testing.T, m Managed) *fakePeers {
	p := peers(t)
	p.uid = m.UID
	p.group = "0::" + m.Unit + "\n"
	p.workerGroup = p.group
	return p
}

func managedPort(t *testing.T, m Managed, peer *fakePeers) *Port {
	t.Helper()
	cfg := fixture(t).cfg
	cfg.Group, cfg.Managed, cfg.Peers = "", &m, peer
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type managedCase struct {
	name string
	set  func(p *fakePeers, m Managed)
	uid  bool // refused at the credentials step
}

func (tc managedCase) peer(t *testing.T, m Managed) *fakePeers {
	p := managedPeers(t, m)
	tc.set(p, m)
	return p
}

func record(group string) string { return "0::" + group + "\n" }

// The refusals the managed rule shares with its start socket.
var managedRefusals = []managedCase{
	{name: "sibling workload", set: func(p *fakePeers, m Managed) {
		p.group = record(managedUnit(managedOtherHex))
		p.workerGroup = p.group
	}},
	{name: "holder uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = uint32(os.Geteuid()) }},
	{name: "daemon uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = m.UID + 1 }},
	{name: "root uid", uid: true, set: func(p *fakePeers, m Managed) { p.uid = 0 }},
	{name: "unrelated cgroup", set: func(p *fakePeers, m Managed) {
		p.group = record("/other")
		p.workerGroup = p.group
	}},
	{name: "holder unit of the stem", set: func(p *fakePeers, m Managed) {
		p.group = record(managedSlice + "/ataniq-m2-" + managedHex + "-holder.service")
		p.workerGroup = p.group
	}},
	{name: "subgroup on the leader", set: func(p *fakePeers, m Managed) { p.group = record(m.Unit + "/x") }},
	{name: "subgroup on a worker", set: func(p *fakePeers, m Managed) { p.workerGroup = record(m.Unit + "/x") }},
	{name: "slice of the unit", set: func(p *fakePeers, m Managed) {
		p.group = record(managedSlice)
		p.workerGroup = p.group
	}},
	{name: "worker outside", set: func(p *fakePeers, m Managed) { p.workerGroup = record("/other") }},
	{name: "zombie leader", set: func(p *fakePeers, m Managed) { p.stat = "123 (peer) Z 1" }},
}

func managedNamed(names ...string) []managedCase {
	var out []managedCase
	for _, tc := range managedRefusals {
		if slices.Contains(names, tc.name) {
			out = append(out, tc)
		}
	}
	return out
}

func managedRefused(t *testing.T, tc managedCase) {
	t.Helper()
	m := managedFixture()
	peer := tc.peer(t, m)
	p := managedPort(t, m, peer)
	c := mem(request(t, "end", "", false))
	runOne(p, c)
	if peer.open || !c.closed || c.reads != 0 || c.writes != 0 || p.Snapshot().Counters.Peer != 1 {
		t.Fatalf("%s: %v reads %d writes %d", tc.name, peer.trace, c.reads, c.writes)
	}
	if tc.uid && !slices.Equal(peer.trace, []string{"cred"}) {
		t.Fatalf("%s: a uid refusal read more: %v", tc.name, peer.trace)
	}
}

func TestManagedHookPeer(t *testing.T) {
	m := managedFixture()
	admitted := []string{"cred", "open", "info", "stat", "group/123", "status", "threads", "group/124", "alive", "close"}

	t.Run("WorkloadOfThisLaunchAdmitted", func(t *testing.T) {
		peer := managedPeers(t, m)
		p := managedPort(t, m, peer)
		c := mem(request(t, "end", "", false))
		runOne(p, c)
		if !slices.Equal(peer.trace, admitted) || c.writes != 1 || peer.open || !c.closed || p.Snapshot().Counters.Peer != 0 {
			t.Fatal(peer.trace, c.writes)
		}
	})
	for name, names := range map[string][]string{
		"SiblingWorkloadSameUIDRefused": {"sibling workload"},
		"HolderUIDRefused":              {"holder uid"},
		"DaemonUIDRefused":              {"daemon uid"},
		"RootUIDRefused":                {"root uid"},
		"WrongCgroupRefused":            {"unrelated cgroup", "holder unit of the stem"},
		"SubgroupOfWorkloadRefused":     {"subgroup on the leader", "subgroup on a worker"},
		"SliceOfWorkloadRefused":        {"slice of the unit"},
		"WorkerThreadOutsideRefused":    {"worker outside"},
		"ZombieLeaderRefused":           {"zombie leader"},
	} {
		t.Run(name, func(t *testing.T) {
			cases := managedNamed(names...)
			if len(cases) != len(names) {
				t.Fatal("missing case", names)
			}
			for _, tc := range cases {
				managedRefused(t, tc)
			}
		})
	}
	t.Run("RefusalReadsNothing", func(t *testing.T) {
		for _, tc := range managedRefusals {
			managedRefused(t, tc)
		}
	})
	t.Run("StartSockSameCheck", func(t *testing.T) {
		for _, tc := range append([]managedCase{{name: "admitted", set: func(*fakePeers, Managed) {}}}, managedRefusals...) {
			peer := tc.peer(t, m)
			c := mem(request(t, "end", "", false))
			err := AdmitManaged(c, peer, m)
			port := managedPort(t, m, tc.peer(t, m))
			pc := mem(request(t, "end", "", false))
			runOne(port, pc)
			if (err == nil) != (pc.writes == 1) || (err != nil) != (port.Snapshot().Counters.Peer == 1) {
				t.Fatalf("%s: AdmitManaged %v, port writes %d", tc.name, err, pc.writes)
			}
			if err != nil && !errors.Is(err, errPeer) {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if peer.open || c.reads != 0 || c.writes != 0 || c.closed {
				t.Fatalf("%s: pidfd open %t, reads %d, writes %d, closed %t", tc.name, peer.open, c.reads, c.writes, c.closed)
			}
			if err == nil && !slices.Equal(peer.trace, admitted) || tc.uid && !slices.Equal(peer.trace, []string{"cred"}) {
				t.Fatalf("%s: %v", tc.name, peer.trace)
			}
		}
		bad := managedPeers(t, m)
		if err := AdmitManaged(nil, bad, Managed{UID: m.UID, GID: m.GID, Unit: "/"}); err == nil || len(bad.trace) != 0 {
			t.Fatal("AdmitManaged read evidence for an invalid workload", err, bad.trace)
		}
		if err := AdmitManaged(nil, nil, m); !errors.Is(err, errPeer) {
			t.Fatal("a nil reader must select the kernel, which refuses a missing socket", err)
		}
	})

	t.Run("ConfigExclusive", func(t *testing.T) {
		cfg := fixture(t).cfg
		cfg.Managed = &m
		if _, err := New(cfg); err == nil {
			t.Fatal("both Group and Managed accepted")
		}
		cfg.Group, cfg.Managed = "", nil
		if _, err := New(cfg); err == nil {
			t.Fatal("neither Group nor Managed accepted")
		}
		cfg.Managed = &m
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		m.Unit = "/changed" // the port holds its own copy
		if p.cfg.Managed.Unit != managedUnit(managedHex) {
			t.Fatal("the port aliases the caller's Managed")
		}
		m = managedFixture()
	})
	t.Run("ConfigRefusesHolderAsWorkload", func(t *testing.T) {
		bad := m
		bad.UID = uint32(os.Geteuid())
		refuseManaged(t, bad)
	})
	t.Run("ConfigRefusesRootWorkload", func(t *testing.T) {
		bad := m
		bad.UID = 0
		refuseManaged(t, bad)
		bad = m
		bad.GID = 0
		refuseManaged(t, bad)
	})
	t.Run("ConfigRefusesBadUnit", func(t *testing.T) {
		good := managedUnit(managedHex)
		for name, unit := range map[string]string{
			"relative":        strings.TrimPrefix(good, "/"),
			"unclean":         managedSlice + "//ataniq-m2-" + managedHex + "-workload.service",
			"trailing slash":  good + "/",
			"root":            "/",
			"empty":           "",
			"holder leaf":     managedSlice + "/ataniq-m2-" + managedHex + "-holder.service",
			"upper hex":       managedUnit(strings.ToUpper(managedHex)),
			"31 hex":          managedUnit(managedHex[:31]),
			"33 hex":          managedUnit(managedHex + "0"),
			"legacy name":     managedSlice + "/ataniq-lead-x.service",
			"trailing .d":     good + ".d",
			"trailing byte":   good + "x",
			"at sign":         managedSlice + "/ataniq-m2-" + managedHex + "-workload@x.service",
			"parent root":     "/ataniq-m2-" + managedHex + "-workload.service",
			"parent no slice": "/ataniq/ataniq-m2-" + managedHex + "-workload.service",
			"bare slice name": "/.slice/ataniq-m2-" + managedHex + "-workload.service",
			"NUL":             good + "\x00",
			"newline":         good + "\n",
		} {
			bad := m
			bad.Unit = unit
			t.Run(name, func(t *testing.T) { refuseManaged(t, bad) })
		}
		if m.Stem() != "ataniq-m2-"+managedHex || (Managed{Unit: "/x"}).Stem() != "" {
			t.Fatal("stem", m.Stem())
		}
	})

	t.Run("ScratchRuleUnchanged", func(t *testing.T) {
		p := peers(t) // the holder's own uid
		for _, group := range []string{"/unit", "/unit/agent"} {
			p.group, p.workerGroup = record(group), record(group)
			if err := admit(nil, p, "/unit"); err != nil {
				t.Fatal(group, err)
			}
		}
		p = peers(t)
		p.uid = m.UID
		if err := admit(nil, p, "/unit"); !errors.Is(err, errPeer) {
			t.Fatal("the workload uid passed the scratch rule", err)
		}
		p = managedPeers(t, m)
		if err := admit(nil, p, m.Unit); !errors.Is(err, errPeer) {
			t.Fatal("the workload uid passed the scratch rule in its own unit", err)
		}
	})
}

func refuseManaged(t *testing.T, m Managed) {
	t.Helper()
	if err := m.Validate(); err == nil {
		t.Fatalf("Validate accepted %+v", m)
	}
	cfg := fixture(t).cfg
	cfg.Group, cfg.Managed = "", &m
	if _, err := New(cfg); err == nil {
		t.Fatalf("New accepted %+v", m)
	}
	peer := managedPeers(t, m)
	if err := AdmitManaged(nil, peer, m); err == nil || len(peer.trace) != 0 {
		t.Fatalf("AdmitManaged accepted %+v: %v", m, peer.trace)
	}
}
