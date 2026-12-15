package peeradmit

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Moved from the hook port with liveLeader.
func TestLiveLeader(t *testing.T) {
	for _, tc := range []struct {
		stat string
		live bool
	}{
		{"123 (peer) R 1", true},
		{"123 (spaces ) Z (\nand parens)) t 1", true},
		{"123 (peer) Z 1", false},
		{"123 (peer) X 1", false},
		{"123 (pretend) R 1) Z 1", false},
		{"124 (peer) R 1", false},
		{"123 peer) R 1", false},
		{"123 (peer R 1", false},
		{"123 (peer) Running 1", false},
		{"123 (peer) ", false},
		{"123 (peer) S " + strings.Repeat("0", procLimit), false},
	} {
		if got := liveLeader(123, []byte(tc.stat)); got != tc.live {
			t.Errorf("liveLeader(%.48q) = %v, want %v", tc.stat, got, tc.live)
		}
	}
}

// Moved from the hook port with allowedThreadCount and readProc.
func TestStatusThreadCount(t *testing.T) {
	for _, bad := range []string{"", "NotThreads: 1", "Threads:", "Threads: 0",
		"Threads: -1", "Threads: 4097", "Threads: 1 extra", "Threads: 2\nThreads: 2"} {
		if allowedThreadCount([]byte(bad)) {
			t.Errorf("accepted %q", bad)
		}
	}
	// A full supplementary group list precedes Threads in proc status.
	record := "Groups:\t" + strings.Repeat("4294967294 ", 65536) + "\nThreads:\t4096\n"
	name := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(name, []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := readProc(name, statusLimit)
	if err != nil || !allowedThreadCount(b) {
		t.Fatalf("refused peer at thread limit with many groups: %v", err)
	}
	if err := os.Truncate(name, statusLimit+1); err != nil {
		t.Fatal(err)
	}
	if _, err := readProc(name, statusLimit); !errors.Is(err, errPeer) {
		t.Fatalf("oversize status: %v", err)
	}
}

func TestCgroupPathBytes(t *testing.T) {
	const parent = "/unit"
	for _, tc := range []struct {
		component string
		valid     bool
	}{
		{"my-unit", true},
		{`my\x2dunit`, true},
		{"my\x1bunit", false},
		{"my\tunit", false},
		{"my\x7funit", false},
		{"my\x01unit", false},
		{"my-unit\n", false},
	} {
		group := parent + "/" + tc.component
		if got := ValidGroup(group); got != tc.valid {
			t.Errorf("ValidGroup(%q) = %v, want %v", group, got, tc.valid)
		}
		got, err := ControlGroup([]byte("0::" + group + "\n"))
		if tc.valid {
			if err != nil || got != group {
				t.Errorf("ControlGroup for %q returned %q, %v", group, got, err)
			}
		} else if !errors.Is(err, ErrRefused) {
			t.Errorf("ControlGroup for %q returned %v, want ErrRefused", group, err)
		}
		// Match the reference itself, then match a child of a clean reference.
		for _, ref := range []string{group, parent} {
			if got := WithinGroup(ref, group); got != tc.valid {
				t.Errorf("WithinGroup(%q, %q) = %v, want %v", ref, group, got, tc.valid)
			}
			for _, exact := range []bool{true, false} {
				rule := Rule{Ref: ref, Exact: exact}
				want := tc.valid && (!exact || ref == group)
				if got := rule.Allows(group); got != want {
					t.Errorf("Rule{Ref: %q, Exact: %t}.Allows(%q) = %v, want %v", ref, exact, group, got, want)
				}
			}
		}
	}
}

func TestRuleAllows(t *testing.T) {
	for _, tc := range []struct {
		rule  Rule
		group string
		allow bool
	}{
		{Rule{Ref: "/a/u"}, "/a/u", true},
		{Rule{Ref: "/a/u"}, "/a/u/x", true},
		{Rule{Ref: "/a/u"}, "/a/ux", false},
		{Rule{Ref: "/a/u"}, "/a", false},
		{Rule{Ref: "/a/u"}, "/a/u/../v", false},
		{Rule{Ref: "/a/u"}, "/a/u/\n", false},
		{Rule{Ref: "/a/u", Exact: true}, "/a/u", true},
		{Rule{Ref: "/a/u", Exact: true}, "/a/u/x", false},
		{Rule{Ref: "/"}, "/a", false},
		{Rule{Ref: "/", Exact: true}, "/", false},
		{Rule{Ref: "a/u"}, "a/u", false},
	} {
		if got := tc.rule.Allows(tc.group); got != tc.allow {
			t.Errorf("%+v allows %q = %v, want %v", tc.rule, tc.group, got, tc.allow)
		}
	}
	if !WithinGroup("/a", "/a/b") || WithinGroup("/", "/a") || !ValidGroup("/") || ValidGroup("/a/") {
		t.Fatal("WithinGroup or ValidGroup")
	}
}

const (
	testUID   = 4242
	testPID   = 300
	testGroup = "/qargi.slice/unit.service"
)

// The walk on the fake: each case changes one piece of a peer that the rule
// admits, and every pidfd handed out is closed again.
func TestWalkOnFake(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rule   Rule
		set    func(*Fake)
		admit  bool
		leader bool // the refusal is ErrLeaderState
	}{
		{name: "admitted", admit: true},
		{name: "admitted below", rule: Rule{UID: testUID, Ref: "/qargi.slice"}, admit: true},
		{name: "exact refuses below", set: func(f *Fake) { f.Group = testGroup + "/sub" }},
		{name: "other uid", set: func(f *Fake) { f.UID++ }},
		{name: "root under a root rule", rule: Rule{UID: 0, Ref: testGroup, Exact: true}, set: func(f *Fake) { f.UID = 0 }, admit: true},
		{name: "thread outside", set: func(f *Fake) { f.TaskGroups = map[string]string{"302": "/other.service"} }},
		{name: "leader outside", set: func(f *Fake) { f.TaskGroups = map[string]string{"300": "/other.service"} }},
		{name: "zombie leader", set: func(f *Fake) { f.ProcStat = "300 (peer) Z 1" }, leader: true},
		{name: "dead leader", set: func(f *Fake) { f.ProcStat = "300 (peer) X 1" }, leader: true},
		{name: "dead process", set: func(f *Fake) { f.Dead = true }},
		{name: "too many threads", set: func(f *Fake) { f.ProcStatus = "Threads:\t4097\n" }},
		{name: "threads grew after status", set: func(f *Fake) {
			f.ProcStatus = "Threads:\t3\n"
			for i := range MaxThreads {
				f.Tasks = append(f.Tasks, strconv.Itoa(testPID+3+i))
			}
		}},
		{name: "no leader task", set: func(f *Fake) { f.Tasks = f.Tasks[1:] }},
		{name: "pid mismatch", set: func(f *Fake) { f.Info = "Pid:\t9\n" }},
		{name: "vanished worker", set: func(f *Fake) { f.TaskErrs = map[string]error{"301": unix.ENOENT} }, admit: true},
		{name: "unreadable worker", set: func(f *Fake) { f.TaskErrs = map[string]error{"301": unix.EACCES} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFake(testUID, testPID, 3, testGroup)
			if tc.set != nil {
				tc.set(f)
			}
			rule := tc.rule
			if rule == (Rule{}) {
				rule = Rule{UID: testUID, Ref: testGroup, Exact: true}
			}
			err := Walk(nil, f, rule)
			switch {
			case tc.admit && err != nil:
				t.Fatalf("refused: %v", err)
			case !tc.admit && err == nil:
				t.Fatal("admitted")
			case tc.leader && !errors.Is(err, ErrLeaderState):
				t.Fatalf("got %v, want the leader state refusal", err)
			case !tc.admit && !errors.Is(err, ErrRefused) && !errors.Is(err, unix.EACCES):
				t.Fatalf("got %v, want a refusal", err)
			}
			if n := f.Open(); n != 0 {
				t.Fatalf("%d pidfds left open", n)
			}
		})
	}
}

func TestWalkCredentialsUnreadable(t *testing.T) {
	f := NewFake(testUID, testPID, 1, testGroup)
	f.CredErr = unix.ENOTCONN
	if err := Walk(nil, f, Rule{UID: testUID, Ref: testGroup}); !errors.Is(err, unix.ENOTCONN) {
		t.Fatalf("got %v", err)
	}
}

// The gate peers entry of a managed lead names the workload's account and the
// instance's slice with below true, because the workload's unit name is made
// anew for each launch. The walk of such an entry admits the workload of any
// launch under the slice and refuses what is not the lead's: another
// account, another slice, and a thread outside the slice. An entry that names
// one launch's unit exactly admits that launch alone.
func TestWalkManagedWorkloadUnderItsSlice(t *testing.T) {
	const (
		workloadUID = 4301
		slice       = "/sample.slice/sample-0123456789abcdef.slice"
		firstUnit   = slice + "/sample-m2-00112233445566778899aabbccddeeff-workload.service"
		secondUnit  = slice + "/sample-m2-ffeeddccbbaa99887766554433221100-workload.service"
	)
	below := Rule{UID: workloadUID, Ref: slice}
	for _, tc := range []struct {
		name  string
		rule  Rule
		uid   uint32
		group string
		set   func(*Fake)
		admit bool
	}{
		{name: "the first launch", rule: below, uid: workloadUID, group: firstUnit, admit: true},
		{name: "a later launch, another unit name", rule: below, uid: workloadUID, group: secondUnit, admit: true},
		{name: "a group the unit made below itself", rule: below, uid: workloadUID, group: secondUnit + "/sandbox", admit: true},
		{name: "a thread in another unit of the same slice", rule: below, uid: workloadUID, group: firstUnit,
			set: func(f *Fake) { f.TaskGroups = map[string]string{"301": secondUnit} }, admit: true},
		{name: "the holder's account in the same slice", rule: below, uid: workloadUID + 1, group: slice + "/sample-m2-00112233445566778899aabbccddeeff-holder.service"},
		{name: "another instance's slice", rule: below, uid: workloadUID,
			group: "/sample.slice/sample-fedcba9876543210.slice/sample-m2-00112233445566778899aabbccddeeff-workload.service"},
		{name: "a slice whose name only starts like it", rule: below, uid: workloadUID,
			group: slice + "x/sample-m2-00112233445566778899aabbccddeeff-workload.service"},
		{name: "the parent slice", rule: below, uid: workloadUID, group: "/sample.slice"},
		{name: "a thread outside the slice", rule: below, uid: workloadUID, group: firstUnit,
			set: func(f *Fake) { f.TaskGroups = map[string]string{"302": "/system.slice/other.service"} }},
		{name: "an exact entry admits the launch it names", rule: Rule{UID: workloadUID, Ref: firstUnit, Exact: true}, uid: workloadUID, group: firstUnit, admit: true},
		{name: "an exact entry refuses the next launch", rule: Rule{UID: workloadUID, Ref: firstUnit, Exact: true}, uid: workloadUID, group: secondUnit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFake(tc.uid, testPID, 3, tc.group)
			if tc.set != nil {
				tc.set(f)
			}
			err := Walk(nil, f, tc.rule)
			switch {
			case tc.admit && err != nil:
				t.Fatalf("refused: %v", err)
			case !tc.admit && !errors.Is(err, ErrRefused):
				t.Fatalf("got %v, want a refusal", err)
			}
			if n := f.Open(); n != 0 {
				t.Fatalf("%d pidfds left open", n)
			}
		})
	}
}

// A poll interrupted by a signal is repeated, not reported as a failed
// admission; a real poll error is still returned.
func TestAliveRetriesAnInterruptedPoll(t *testing.T) {
	calls := 0
	interrupted := func(p []unix.PollFd, _ int) (int, error) {
		calls++
		if calls < 3 {
			return -1, unix.EINTR
		}
		return 0, nil
	}
	if alive, err := aliveWith(7, interrupted); !alive || err != nil || calls != 3 {
		t.Fatalf("alive %v, err %v after %d polls; want true, nil after 3", alive, err, calls)
	}
	exited := func(p []unix.PollFd, _ int) (int, error) {
		p[0].Revents = unix.POLLIN
		return 1, nil
	}
	if alive, err := aliveWith(7, exited); alive || err != nil {
		t.Fatalf("exited peer: alive %v, err %v", alive, err)
	}
	failed := func([]unix.PollFd, int) (int, error) { return -1, unix.EBADF }
	if alive, err := aliveWith(7, failed); alive || !errors.Is(err, unix.EBADF) {
		t.Fatalf("failed poll: alive %v, err %v", alive, err)
	}
}
