package peeradmit

import (
	"errors"
	"net"
	"strconv"
	"sync"

	"golang.org/x/sys/unix"
)

// fakeFD is the descriptor number a Fake hands out for a pidfd. It is never
// a real descriptor: the Fake checks it and never closes it.
const fakeFD = 1 << 30

// Fake is a [Reader] that answers from its fields for one process, for tests:
// it ignores the connection. Set the fields before the first read; reads may
// then run concurrently. Every answer that is not set is that of a live
// process whose leader and threads are all in Group.
type Fake struct {
	// UID and PID are the credentials of the connection (SO_PEERCRED).
	UID uint32
	PID int
	// Info is the pidfd's fdinfo; "" means "Pid:\t<PID>\n".
	Info string
	// ProcStat is the leader's proc stat; "" means "<PID> (peer) S 1".
	ProcStat string
	// ProcStatus is the proc status; "" means "Threads:\t<len(Tasks)>\n".
	ProcStatus string
	// Tasks are the names in the task folder, the leader's among them.
	Tasks []string
	// Group is the cgroup path of every task that TaskGroups does not name.
	Group string
	// TaskGroups gives a task its own cgroup path.
	TaskGroups map[string]string
	// TaskErrs makes reading a task's cgroup fail.
	TaskErrs map[string]error
	// Dead makes the pidfd's poll report the process gone.
	Dead bool
	// CredErr, when set, is what Credentials returns.
	CredErr error

	mu   sync.Mutex
	open int
}

// NewFake is a live process of uid whose leader is pid and which has threads
// threads (the leader and pid+1 on), all in group.
func NewFake(uid uint32, pid, threads int, group string) *Fake {
	f := &Fake{UID: uid, PID: pid, Group: group}
	for i := range threads {
		f.Tasks = append(f.Tasks, strconv.Itoa(pid+i))
	}
	return f
}

var errFakeFD = errors.New("peeradmit: the fake's pidfd is not held")

// Open is the number of pidfds handed out and not yet closed.
func (f *Fake) Open() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open
}

func (f *Fake) held(fd int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fd != fakeFD || f.open <= 0 {
		return errFakeFD
	}
	return nil
}

func (f *Fake) Credentials(net.Conn) (*unix.Ucred, error) {
	if f.CredErr != nil {
		return nil, f.CredErr
	}
	return &unix.Ucred{Pid: int32(f.PID), Uid: f.UID}, nil
}

func (f *Fake) PIDFD(net.Conn) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open++
	return fakeFD, nil
}

func (f *Fake) FDInfo(fd int) ([]byte, error) {
	if err := f.held(fd); err != nil {
		return nil, err
	}
	if f.Info != "" {
		return []byte(f.Info), nil
	}
	return []byte("Pid:\t" + strconv.Itoa(f.PID) + "\n"), nil
}

// process refuses a proc read of another process, or one made while no
// pidfd is held.
func (f *Fake) process(pid int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open <= 0 {
		return errFakeFD
	}
	if pid != f.PID {
		return unix.ESRCH
	}
	return nil
}

func (f *Fake) Stat(pid int) ([]byte, error) {
	if err := f.process(pid); err != nil {
		return nil, err
	}
	if f.ProcStat != "" {
		return []byte(f.ProcStat), nil
	}
	return []byte(strconv.Itoa(f.PID) + " (peer) S 1"), nil
}

func (f *Fake) Status(pid int) ([]byte, error) {
	if err := f.process(pid); err != nil {
		return nil, err
	}
	if f.ProcStatus != "" {
		return []byte(f.ProcStatus), nil
	}
	return []byte("Threads:\t" + strconv.Itoa(len(f.Tasks)) + "\n"), nil
}

func (f *Fake) Threads(pid int) ([]string, error) {
	if err := f.process(pid); err != nil {
		return nil, err
	}
	return append([]string(nil), f.Tasks...), nil
}

func (f *Fake) Cgroup(pid int, tid string) ([]byte, error) {
	if err := f.process(pid); err != nil {
		return nil, err
	}
	if err := f.TaskErrs[tid]; err != nil {
		return nil, err
	}
	group, ok := f.TaskGroups[tid]
	if !ok {
		group = f.Group
	}
	return []byte("0::" + group + "\n"), nil
}

func (f *Fake) Alive(fd int) (bool, error) {
	if err := f.held(fd); err != nil {
		return false, err
	}
	return !f.Dead, nil
}

func (f *Fake) CloseFD(fd int) error {
	if err := f.held(fd); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open--
	return nil
}
