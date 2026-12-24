package recorder

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
)

// fakeClock is a clock that moves only when a test moves it.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	clk  *fakeClock
	c    chan time.Time
	when time.Time
	d    time.Duration
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
}

func (k *fakeClock) Now() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.now
}

func (k *fakeClock) NewTimer(d time.Duration) Timer {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := &fakeTimer{clk: k, c: make(chan time.Time, 1), when: k.now.Add(d), d: d}
	if d <= 0 {
		t.c <- k.now
		return t
	}
	k.timers = append(k.timers, t)
	return t
}

func (t *fakeTimer) C() <-chan time.Time { return t.c }

func (t *fakeTimer) Stop() bool {
	k := t.clk
	k.mu.Lock()
	defer k.mu.Unlock()
	i := slices.Index(k.timers, t)
	if i < 0 {
		return false
	}
	k.timers = slices.Delete(k.timers, i, i+1)
	return true
}

// advance moves the time on and fires every timer that is due.
func (k *fakeClock) advance(d time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.now = k.now.Add(d)
	kept := k.timers[:0]
	for _, t := range k.timers {
		if t.when.After(k.now) {
			kept = append(kept, t)
			continue
		}
		t.c <- k.now
	}
	clear(k.timers[len(kept):])
	k.timers = kept
}

// pending counts the timers of duration d that wait.
func (k *fakeClock) pending(d time.Duration) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, t := range k.timers {
		if t.d == d {
			n++
		}
	}
	return n
}

// fakeDisk is the host's disk with faults a test sets.
type fakeDisk struct {
	OSDisk
	mu       sync.Mutex
	free     uint64
	total    uint64
	writeErr error         // every write fails with it while set
	hang     chan struct{} // every write waits for it to close while set
	hanging  atomic.Int32  // writes that wait on hang
	// segFailAt is the write to each segment file, counted from 1, that
	// fails with segErr; 0 is none.
	segFailAt int
	segErr    error
	// removeErr is the error of the unlink of a path, by path; the unlink
	// does not happen while one is set.
	removeErr map[string]error
	uid       map[string]uint32
	gid       map[string]uint32
}

func newDisk() *fakeDisk {
	return &fakeDisk{free: 100 << 30, total: 200 << 30, uid: map[string]uint32{}, gid: map[string]uint32{}}
}

func (d *fakeDisk) owners(path string, fi Info) Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	if u, ok := d.uid[path]; ok {
		fi.UID = u
	}
	if g, ok := d.gid[path]; ok {
		fi.GID = g
	}
	return fi
}

func (d *fakeDisk) Lstat(path string) (Info, error) {
	fi, err := d.OSDisk.Lstat(path)
	return d.owners(path, fi), err
}

func (d *fakeDisk) ReadSmall(path string, max int) ([]byte, Info, error) {
	b, fi, err := d.OSDisk.ReadSmall(path, max)
	return b, d.owners(path, fi), err
}

func (d *fakeDisk) Free(string) (uint64, uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.free, d.total, nil
}

func (d *fakeDisk) Remove(path string) error {
	d.mu.Lock()
	err := d.removeErr[path]
	d.mu.Unlock()
	if err != nil {
		return &fs.PathError{Op: "unlink", Path: path, Err: err}
	}
	return d.OSDisk.Remove(path)
}

func (d *fakeDisk) Create(path string, perm fs.FileMode) (File, error) {
	f, err := d.OSDisk.Create(path, perm)
	if err != nil {
		return nil, err
	}
	return &fakeFile{d: d, f: f, seg: strings.HasSuffix(path, SegmentSuffix)}, nil
}

func (d *fakeDisk) set(f func(*fakeDisk)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

type fakeFile struct {
	d      *fakeDisk
	f      File
	seg    bool // a segment file
	writes int
}

func (f *fakeFile) Write(p []byte) (int, error) {
	f.d.mu.Lock()
	err, hang := f.d.writeErr, f.d.hang
	if f.seg {
		f.writes++
		if f.writes == f.d.segFailAt {
			err = f.d.segErr
		}
	}
	f.d.mu.Unlock()
	if hang != nil {
		f.d.hanging.Add(1)
		<-hang
	}
	if err != nil {
		return 0, err
	}
	return f.f.Write(p)
}

func (f *fakeFile) Sync() error  { return f.f.Sync() }
func (f *fakeFile) Close() error { return f.f.Close() }

// fakeHub is the attach function: it hands each connection to the test.
type fakeHub struct {
	mu    sync.Mutex
	err   error
	tries int
	conns chan net.Conn
}

func (h *fakeHub) attach(c net.Conn) error {
	h.mu.Lock()
	h.tries++
	err := h.err
	h.mu.Unlock()
	if err != nil {
		return err
	}
	h.conns <- c
	return nil
}

func (h *fakeHub) attempts() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tries
}

// rig is a recorder on a fake clock, disk and hub, with right folders and a
// switch of seven days.
type rig struct {
	t       *testing.T
	clk     *fakeClock
	disk    *fakeDisk
	hub     *fakeHub
	cfg     Config
	rec     *Recorder
	root    string
	folder  string
	project string
	switchF string

	mu     sync.Mutex
	states []Status
}

const testProject = "demo"

func newRig(t *testing.T, lim Limits) *rig {
	t.Helper()
	if tmp := os.Getenv("TMPDIR"); tmp != "" && !strings.HasPrefix(t.TempDir(), tmp) {
		t.Fatalf("the test folder is not below TMPDIR %s", tmp)
	}
	root := t.TempDir()
	r := &rig{
		t: t, clk: newClock(), disk: newDisk(), hub: &fakeHub{conns: make(chan net.Conn, 4)},
		root: root, folder: filepath.Join(root, "recordings"),
	}
	r.project = filepath.Join(r.folder, testProject)
	sw := filepath.Join(root, "switch")
	r.switchF = filepath.Join(sw, testProject)
	must(t, os.Mkdir(r.folder, 0o755))
	must(t, os.Chmod(r.folder, 0o755))
	must(t, os.Mkdir(r.project, 0o700))
	must(t, os.Chmod(r.project, 0o750|fs.ModeSetgid))
	must(t, os.Mkdir(sw, 0o755))
	must(t, os.Chmod(sw, 0o755))
	r.writeSwitch("7d\n")
	if lim.OpTimeout == 0 {
		lim.OpTimeout = 7 * time.Second
	}
	r.cfg = Config{
		Attach: r.hub.attach, Folder: r.folder, SwitchDir: sw, Project: testProject,
		Lead: "demo/lead", Launch: wire.LaunchID{Epoch: 3, Intent: "000102030405060708090a0b0c0d0e0f"},
		RootUID: uint32(os.Getuid()), HolderUID: uint32(os.Getuid()), DeskGID: uint32(os.Getgid()),
		Clock: r.clk, Disk: r.disk, Limits: lim,
		OnState: func(s Status) {
			r.mu.Lock()
			r.states = append(r.states, s)
			r.mu.Unlock()
		},
	}
	return r
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (r *rig) writeSwitch(line string) {
	r.t.Helper()
	_ = os.Remove(r.switchF)
	must(r.t, os.WriteFile(r.switchF, []byte(line), 0o644))
	must(r.t, os.Chmod(r.switchF, 0o644))
}

func (r *rig) start() {
	r.t.Helper()
	rec, err := New(r.cfg)
	if err != nil {
		r.t.Fatalf("New: %v", err)
	}
	r.rec = rec
	rec.Start()
	r.t.Cleanup(func() {
		// Stop's budget runs on the rig's clock, which nothing moves here,
		// so the wait for it has a deadline of real time: a recorder that
		// does not end is reported, not left to the test binary's timeout.
		ended := make(chan bool, 1)
		go func() { ended <- rec.Stop(time.Second) }()
		select {
		case ok := <-ended:
			if !ok {
				r.t.Error("the recorder did not end within its budget")
			}
		case <-time.After(10 * time.Second):
			r.t.Error("Stop did not return within 10 s of real time")
		}
	})
}

// nextConn waits for the recorder's next connection, moving the clock on a
// minute each time the recorder waits on its minute timer with no file
// operation running and no snapshot bound (waiting). While a connection is open the recorder never attaches
// again (no segment is open to rotate), so a new connection shows that the
// recorder handled the old one's end.
func (r *rig) nextConn() *hubConn {
	r.t.Helper()
	var hc *hubConn
	r.eventually("the next connection", func() bool {
		select {
		case c := <-r.hub.conns:
			hc = &hubConn{t: r.t, c: c}
			r.t.Cleanup(func() { c.Close() })
			return true
		default:
		}
		if r.waiting() {
			r.clk.advance(time.Minute)
		}
		return false
	})
	return hc
}

// eventually waits up to ten seconds of real time for cond.
func (r *rig) eventually(what string, cond func() bool) {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting for %s; status %+v", what, r.rec.Status())
		}
		time.Sleep(time.Millisecond)
	}
}

// idle waits until the recorder waits on its minute timer and runs no file
// operation.
func (r *rig) idle() {
	r.t.Helper()
	r.eventually("the minute wait", r.waiting)
}

// waiting reports whether the recorder waits on its minute timer alone: one
// Retry timer, no file operation's timer and no snapshot bound. A connection
// that waits for its first snapshot has a Retry timer too (its minute check),
// so without the last condition a move of the clock by a minute would fire
// its bound; only a test that means to fires the bound.
func (r *rig) waiting() bool {
	return r.clk.pending(r.rec.lim.Retry) == 1 && r.clk.pending(r.rec.lim.OpTimeout) == 0 &&
		r.clk.pending(snapshotWait) == 0
}

func (r *rig) state() string { return r.rec.Status().State }

func (r *rig) waitState(code string) {
	r.t.Helper()
	r.eventually("state "+code, func() bool { return r.state() == code })
}

func (r *rig) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.states {
		out = append(out, s.State)
	}
	return out
}

// conn waits for the recorder's next connection.
func (r *rig) conn() *hubConn {
	r.t.Helper()
	select {
	case c := <-r.hub.conns:
		hc := &hubConn{t: r.t, c: c}
		r.t.Cleanup(func() { c.Close() })
		return hc
	case <-time.After(10 * time.Second):
		r.t.Fatalf("no connection; status %+v", r.rec.Status())
	}
	return nil
}

// noConn checks that no connection is waiting.
func (r *rig) noConn() {
	r.t.Helper()
	select {
	case <-r.hub.conns:
		r.t.Fatal("the recorder attached")
	default:
	}
}

// segments returns the names of the segment files, oldest first.
func (r *rig) segments() []string {
	r.t.Helper()
	ents, err := os.ReadDir(r.project)
	must(r.t, err)
	var out []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), SegmentSuffix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func (r *rig) files() []string {
	r.t.Helper()
	ents, err := os.ReadDir(r.project)
	must(r.t, err)
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// readSegment reads a whole segment.
func (r *rig) readSegment(name string) (leadrecord.Header, []leadrecord.Record) {
	r.t.Helper()
	f, err := os.Open(filepath.Join(r.project, name))
	must(r.t, err)
	defer f.Close()
	rd, err := leadrecord.NewReader(f)
	if err != nil {
		r.t.Fatalf("segment %s: %v", name, err)
	}
	var recs []leadrecord.Record
	for {
		rec, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			r.t.Fatalf("segment %s: %v", name, err)
		}
		recs = append(recs, rec)
	}
	return rd.Header(), recs
}

// hubConn is the hub's end of one recorder connection.
type hubConn struct {
	t *testing.T
	c net.Conn
}

func (h *hubConn) send(typ byte, payload []byte) error {
	_ = h.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return wire.Write(h.c, wire.ToClient, typ, payload)
}

func (h *hubConn) must(typ byte, payload []byte) {
	h.t.Helper()
	if err := h.send(typ, payload); err != nil {
		h.t.Fatalf("send %s: %v", wire.TypeName(typ), err)
	}
}

// pay returns an encoded payload; the tests encode only valid ones.
func pay(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func (h *hubConn) welcome() {
	h.t.Helper()
	h.must(wire.TypeWelcome, pay(wire.EncodeWelcome(wire.Welcome{
		Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: "demo/lead", Epoch: 3,
		Runtime: "fake", Caps: wire.DefaultCaps(),
	})))
}

// snapshot sends what the hub sends at a snapshot point: the snapshot, the
// modes and the size.
func (h *hubConn) snapshot(pos uint64, size wire.Size) {
	h.t.Helper()
	h.must(wire.TypeSnapshot, pay(wire.EncodeSnapshot(pos, []byte("snapshot"))))
	h.must(wire.TypeModes, pay(wire.EncodeModes(wire.Modes{})))
	h.must(wire.TypeSize, pay(wire.EncodeSize(size)))
}

func (h *hubConn) output(pos uint64, data []byte) {
	h.t.Helper()
	h.must(wire.TypeOutput, pay(wire.EncodeOutput(pos, data)))
}

// closed reports whether the recorder let go of the connection: a write fails.
func (h *hubConn) closed() bool {
	_ = h.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := wire.Write(h.c, wire.ToClient, wire.TypeOutput, make([]byte, 8))
	return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
}
