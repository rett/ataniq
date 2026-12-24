package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"ataniq/internal/terminalconsole/deskgrid"
)

// selfExe is the executable a renderer is started from: this process's own
// binary, through /proc, so that the broker runs no other program.
const selfExe = "/proc/self/exe"

// The restart cap of a lead's renderer: at most maxRestarts after a failure in
// restartWindow.
const (
	maxRestarts   = 3
	restartWindow = 10 * time.Minute
	// maxLog bounds what is kept of a renderer's log; the rest is read and dropped.
	maxLog = 4 << 10
)

// How long a renderer that owes an answer may go without giving one.
const (
	renderTimeout = 5 * time.Second
	// renderStartTimeout holds until the first answer, which the start of the
	// process and its confinement come before.
	renderStartTimeout = 15 * time.Second
)

// quietAfter is how long the holder may send nothing before the desk says so. A
// healthy holder sends a check about every five seconds, also for a quiet lead,
// so this normally means a stalled holder, relay or connection. It ends nothing:
// the view takes up again at the next frame.
const quietAfter = 30 * time.Second

// The states of a view, which the broker may show as they are. They are fixed
// texts: nothing a renderer wrote is ever one of them.
const (
	StateRunning   = "running"
	StateNoConfine = "view unavailable: confinement missing"
	StateFailed    = "view failed"
	StateClosed    = "view closed"
	// StateRestartsCap is shown for a view that is not opened (ErrRestartCap).
	// No View has it.
	StateRestartsCap = "view failed: too many restarts"
	// StateNotReceived is a snapshot or the rest of a frame that did not come
	// in time.
	StateNotReceived = "screen not received"
	// StateLost is a stream that broke a rule, a connection that dropped, an
	// end that the daemon did not give as its own closing of the view, or a
	// holder that said it dropped this desk.
	StateLost = "view connection lost"
	// StateHolderEnded is a holder that closed the view without an exit frame.
	// That is all that is known: a holder that is stopped before its lead has
	// ended does it, and so does one that was killed or crashed.
	StateHolderEnded = "view ended by the holder"
	// StateLeadEnded is the holder's exit frame. The desk cannot tell whether the
	// lead exited or was stopped, so the text does not say.
	StateLeadEnded = "lead ended"
)

// ErrRestartCap is returned when a lead's renderer has failed too often.
var ErrRestartCap = errors.New("renderer restarted too often")

// errViewInUse is returned by an exclusive open of a lead whose renderer has
// not ended.
var errViewInUse = errors.New("lead already has a renderer")

// errDiedAtStart is a renderer that was started and failed before it took its
// first size.
var errDiedAtStart = errors.New("renderer died at its start")

// Views holds the renderers, one for each lead being viewed. A lead's bytes
// go to its own renderer and to no other, so lead A's output can never touch
// lead B's picture.
type Views struct {
	// exe and args are what a renderer is started from; the broker sets them
	// to its own binary and the argument render. A test sets another program
	// that is this test binary.
	exe  string
	args []string
	now  func() time.Time
	// beforeSize, if a test sets it, runs between the start of a renderer and its
	// first size.
	beforeSize func(*View)

	// The limits of a view's stream (see the constants of the same names).
	snapshotTimeout, frameTimeout time.Duration
	// refreshEvery is how often the desk worker reads the directory and status again.
	refreshEvery time.Duration
	// recordings is the recordings folder of desk.conf, nil without the key:
	// the worker then starts no listing.
	recordings *recordings

	mu    sync.Mutex
	views map[string]*View
	// failed holds, for each lead, when its renderers that failed were started.
	failed map[string][]time.Time
}

// NewViews returns the broker's renderers manager.
func NewViews() *Views {
	return &Views{
		exe: selfExe, args: []string{renderArg}, now: time.Now,
		snapshotTimeout: snapshotTimeout, frameTimeout: frameTimeout,
		refreshEvery: 2 * time.Second,
		views:        map[string]*View{}, failed: map[string][]time.Time{},
	}
}

// Open returns the view of lead, starting its renderer at the given pane size
// if it has none running. A second Open of a lead with a running renderer
// returns that one: there is never more than one process for a lead. A lead
// whose renderer ended gets a new one. After a failure that is a restart, of
// which there are at most maxRestarts in restartWindow; after that Open returns
// ErrRestartCap. A view that ended for another reason, such as a detach or a
// lost connection, does not count.
//
// A renderer that was started and died before it took its first size counts as a
// failure too. A process that could not be started at all does not: no renderer
// ran, so there is nothing to restart, and the next Open may try again as soon as
// the host can start a process. Nor does a size that no renderer was asked to
// take.
func (vs *Views) Open(lead string, rows, cols int) (*View, error) {
	return vs.open(lead, rows, cols, true)
}

// open is Open when reuse is true. When it is false the open is exclusive, for
// a stream that owns its renderer until that ends: a lead whose renderer has
// not ended gets errViewInUse, never a view that another stream feeds.
func (vs *Views) open(lead string, rows, cols int, reuse bool) (*View, error) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	if v := vs.views[lead]; v != nil && !v.ended() {
		if !reuse {
			return nil, errViewInUse
		}
		return v, nil
	}
	now := vs.now()
	if err := vs.checkCapLocked(lead, now); err != nil {
		return nil, err
	}
	v, err := startView(vs.exe, vs.args, rows, cols, vs.beforeSize)
	if err != nil {
		if errors.Is(err, errDiedAtStart) {
			vs.failed[lead] = append(vs.failed[lead], now)
		}
		return nil, err
	}
	v.started = now
	vs.views[lead] = v
	return v, nil
}

// checkCap returns ErrRestartCap if an open of lead would. A stream asks before
// it spends a view token and a connection to the holder on a view that open
// then refuses.
func (vs *Views) checkCap(lead string) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	return vs.checkCapLocked(lead, vs.now())
}

// checkCapLocked counts the view of lead if that has failed, drops the failures
// that have left the window, and returns ErrRestartCap if too many are left.
func (vs *Views) checkCapLocked(lead string, now time.Time) error {
	if v := vs.views[lead]; v != nil && v.ended() {
		// Its state is final. It leaves the map, so it is counted once.
		delete(vs.views, lead)
		if v.hasFailed() {
			vs.failed[lead] = append(vs.failed[lead], v.started)
		}
	}
	vs.failed[lead] = slices.DeleteFunc(vs.failed[lead], func(started time.Time) bool {
		return now.Sub(started) >= restartWindow
	})
	if len(vs.failed[lead]) > maxRestarts { // the first start is not a restart
		return ErrRestartCap
	}
	return nil
}

// Close ends every renderer.
func (vs *Views) Close() {
	vs.mu.Lock()
	views := vs.views
	vs.views = map[string]*View{}
	vs.mu.Unlock()
	for _, v := range views {
		v.Close()
	}
}

// View is one lead's renderer and its latest picture.
//
// The renderer answers each operation it is sent (a bytes, resize or reset
// frame, or all the frames of one snapshot) with exactly one grid, in order,
// so counting tells which operation a grid answers. The state is StateRunning
// until the first thing that ends the view: a failure, the end of its stream or
// Close. Only a running view has a picture, takes an operation or has a timer.
type View struct {
	cmd *exec.Cmd
	in  *os.File

	started time.Time // by the clock of Views, whose mutex guards it

	// The limits of an answer: startTimeout for the first one, answerTimeout
	// for every other.
	startTimeout, answerTimeout time.Duration

	wmu sync.Mutex // one operation at a time into the pipe; taken before mu

	mu   sync.Mutex
	grid *deskgrid.Grid
	// sent counts the operations and seen the answers. An answer below floor,
	// the number of the latest snapshot, is from before that snapshot and is
	// not shown; while waiting is true no answer is.
	sent, seen, floor uint64
	waiting           bool
	writing           bool // an operation is being written to the pipe
	// watch ends the renderer at watchBy. It is nil when nothing is owed.
	watch   *time.Timer
	watchBy time.Time
	state   string
	heard   time.Time // when the latest frame of the holder came; zero without a stream
	log     []byte
	done    chan struct{}
	updated chan struct{}
}

func newView(cmd *exec.Cmd, in *os.File) *View {
	return &View{
		cmd: cmd, in: in, startTimeout: renderStartTimeout, answerTimeout: renderTimeout,
		state: StateRunning, done: make(chan struct{}), updated: make(chan struct{}, 1),
	}
}

// startView starts one renderer: the executable with exactly three descriptors
// (stdin, stdout and stderr, each a pipe made for it), an empty environment
// and "/" as its folder. The broker marks the descriptors it inherited above
// stderr close-on-exec at startup (closeInheritedOnExec) and opens its own
// close-on-exec, so the renderer inherits no others, and the renderer checks
// that it received only its three pipes. beforeSize is nil or the hook of Views.
func startView(exe string, args []string, rows, cols int, beforeSize func(*View)) (*View, error) {
	cmd, in, out, logr, err := spawn(exe, args)
	if err != nil {
		return nil, err
	}
	v := newView(cmd, in)
	go v.readLog(logr)
	go v.readGrids(out)
	if beforeSize != nil {
		beforeSize(v)
	}
	if err := v.firstSize(rows, cols); err != nil {
		return nil, err
	}
	return v, nil
}

// firstSize gives a new renderer its first size and closes the view if that
// fails. The error is an errDiedAtStart if it is the renderer that failed.
func (v *View) firstSize(rows, cols int) error {
	err := v.Resize(rows, cols)
	if err == nil {
		return nil
	}
	v.Close()
	if v.hasFailed() {
		return fmt.Errorf("%w: %w", errDiedAtStart, err)
	}
	return err
}

// spawn starts the renderer process and returns the broker's ends of its three
// pipes: the writer of its input, and the readers of its output and its log.
// This is the one place the broker starts a process.
func spawn(exe string, args []string) (cmd *exec.Cmd, in, out, logr *os.File, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, nil, nil, nil, err
	}
	logR, logW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, nil, nil, nil, err
	}
	cmd = exec.Command(exe, args...)
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, logW
	err = cmd.Start()
	inR.Close()
	outW.Close()
	logW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		logR.Close()
		return nil, nil, nil, nil, fmt.Errorf("start the renderer: %w", err)
	}
	return cmd, inW, outR, logR, nil
}

func (v *View) readLog(r *os.File) {
	defer r.Close()
	b := make([]byte, 512)
	for {
		n, err := r.Read(b)
		v.mu.Lock()
		if room := maxLog - len(v.log); room > 0 {
			v.log = append(v.log, b[:min(n, room)]...)
		}
		v.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// armLocked starts the time limit of the next answer, in place of the one
// before. A write to the pipe has the same limit, so that one which blocks ends
// even if the pipe does not break; if the pipe takes no deadline, the timer
// still ends the renderer, which breaks the pipe.
func (v *View) armLocked() {
	v.disarmLocked()
	limit := v.answerTimeout
	if v.seen == 0 {
		limit = v.startTimeout
	}
	v.watchBy = time.Now().Add(limit)
	v.in.SetWriteDeadline(v.watchBy)
	var timer *time.Timer
	timer = time.AfterFunc(limit, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		// An answer, a failure or Close may have come while this waited.
		if v.watch == timer {
			v.failLocked()
			v.cmd.Process.Kill()
		}
	})
	v.watch = timer
}

func (v *View) disarmLocked() {
	if v.watch == nil {
		return
	}
	v.watch.Stop()
	v.watch = nil
	v.in.SetWriteDeadline(time.Time{})
}

// failLocked ends the life of a running view: the picture goes at once, before
// the process has ended, and the state stays a failure whatever closes the view
// later. The caller ends the process.
func (v *View) failLocked() {
	if v.state == StateRunning {
		v.endLocked(StateFailed)
	}
}

// endLocked also ends a write in progress, whatever becomes of the pipe.
func (v *View) endLocked(state string) {
	v.state = state
	v.grid = nil
	v.disarmLocked()
	v.in.SetWriteDeadline(time.Now())
	v.notify()
}

// notify tells the reader of Updated that the picture or the state changed.
func (v *View) notify() {
	select {
	case v.updated <- struct{}{}:
	default:
	}
}

// acceptGrid takes g as the answer to the oldest operation without one, and
// shows it unless a snapshot or invalidate has made it stale. It reports false
// when the view is over: it had ended, no answer was owed, or the answer came
// after its limit, even if the timer has not run yet.
func (v *View) acceptGrid(g *deskgrid.Grid) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.state != StateRunning {
		return false
	}
	if v.seen == v.sent || v.watch != nil && !time.Now().Before(v.watchBy) {
		v.failLocked()
		return false
	}
	v.seen++
	if v.seen < v.sent || v.writing {
		v.armLocked() // this answer is progress: the next has a full limit
	} else {
		v.disarmLocked()
	}
	if !v.waiting && v.seen >= v.floor {
		v.grid = g
		v.notify()
	}
	return true
}

// readGrids decodes grids until the renderer's output ends or breaks a rule,
// then waits for the process and sets the state from how it ended.
func (v *View) readGrids(r *os.File) {
	defer r.Close()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		g, err := deskgrid.DecodeGrid(br)
		if err != nil || !v.acceptGrid(g) {
			break
		}
	}
	// The picture goes before the pipe is drained, which can take longer than
	// the next repaint.
	v.mu.Lock()
	v.failLocked()
	v.mu.Unlock()
	// A renderer that wrote a grid that breaks a rule is killed: its output is
	// no longer read, and it must not block on a full pipe.
	v.cmd.Process.Kill()
	io.Copy(io.Discard, br)
	err := v.cmd.Wait()
	v.in.Close()
	v.mu.Lock()
	if v.state == StateFailed && exitCode(err) == renderNoConfine {
		v.state = StateNoConfine
	}
	v.mu.Unlock()
	close(v.done)
	v.notify()
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err == nil {
		return 0
	}
	return -1
}

func (v *View) ended() bool {
	select {
	case <-v.done:
		return true
	default:
		return false
	}
}

// reserveLocked counts one operation, which one answer will follow. A snapshot
// replaces the picture, so the one before it goes now.
func (v *View) reserveLocked(kind deskgrid.Kind) {
	v.sent++
	if kind == deskgrid.KindSnapshot {
		v.floor = v.sent
		v.waiting = false
		v.grid = nil
		v.notify()
	}
}

// send writes one operation, every frame of it. Its callers check the payload
// first, so an error here is the renderer's or its pipe's and fails the view,
// unless Close came first.
func (v *View) send(kind deskgrid.Kind, payload []byte) error {
	v.wmu.Lock()
	defer v.wmu.Unlock()
	v.mu.Lock()
	if v.state != StateRunning {
		v.mu.Unlock()
		return io.ErrClosedPipe
	}
	v.reserveLocked(kind)
	v.writing = true
	if v.watch == nil {
		v.armLocked()
	}
	v.mu.Unlock()

	var err error
	if kind == deskgrid.KindSnapshot {
		err = deskgrid.WriteSnapshot(v.in, payload)
	} else {
		err = deskgrid.WriteFrame(v.in, kind, payload)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.writing = false
	if err != nil {
		v.failLocked()
		v.cmd.Process.Kill()
	} else if v.seen == v.sent {
		v.disarmLocked()
	}
	return err
}

// Feed gives the renderer bytes of its lead's output, in frames of at most
// deskgrid.MaxPayload.
func (v *View) Feed(b []byte) error {
	for len(b) > 0 {
		n := min(len(b), deskgrid.MaxPayload)
		if err := v.send(deskgrid.KindBytes, b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// Resize tells the renderer the size of its pane.
func (v *View) Resize(rows, cols int) error {
	p, err := deskgrid.ResizePayload(rows, cols)
	if err != nil {
		return err
	}
	return v.send(deskgrid.KindResize, p)
}

// restore replaces the picture with a snapshot, whose grid is the next one
// shown. A snapshot of a size the frames cannot carry is refused with
// deskgrid.ErrFrame and changes nothing.
func (v *View) restore(b []byte) error {
	if len(b) == 0 || len(b) > deskgrid.SnapshotLimit {
		return fmt.Errorf("%w: snapshot of %d bytes", deskgrid.ErrFrame, len(b))
	}
	return v.send(deskgrid.KindSnapshot, b)
}

// invalidate takes the picture away and shows no other until a restore. It does
// not wait for an operation that is being written.
func (v *View) invalidate() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.grid = nil
	v.waiting = true
	v.notify()
}

// Grid is the picture: the latest grid the renderer sent, or nil when there is
// none to show, as before the first and after the end of the view.
func (v *View) Grid() *deskgrid.Grid {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.grid
}

// State is one of the fixed state texts.
func (v *View) State() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

// hasFailed reports whether it is the renderer's failure that ended the view.
func (v *View) hasFailed() bool {
	state := v.State()
	return state == StateFailed || state == StateNoConfine
}

// display is State and Grid read together. A failed renderer must not look live
// because its last grid and its state were read on two sides of the failure.
func (v *View) display() (string, *deskgrid.Grid) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state, v.grid
}

// settled reports whether the renderer has answered every operation it was given.
func (v *View) settled() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.sent == v.seen
}

// hear notes that a frame of the holder came at now.
func (v *View) hear(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.heard = now
}

// quiet reports whether the holder has sent no frame for quietAfter.
func (v *View) quiet(now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !v.heard.IsZero() && now.Sub(v.heard) >= quietAfter
}

// Updated receives a value when a new grid arrived or the state changed.
func (v *View) Updated() <-chan struct{} { return v.updated }

// Done is closed when the renderer has ended.
func (v *View) Done() <-chan struct{} { return v.done }

// Log is what the renderer wrote to its log pipe, up to a bound, with every
// character that may not be shown replaced. It is for a diagnostic line, not
// for the screen.
func (v *View) Log() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return deskgrid.FilterText(string(v.log))
}

// Close ends the view because it is not wanted any more. It may be called again,
// and at any time.
func (v *View) Close() { v.end(StateClosed) }

// end ends the renderer: its input is closed, which ends a healthy one, and the
// process is killed. It returns when the process has ended. The state says why
// a running view ended; a view that had ended keeps the state it has.
func (v *View) end(state string) {
	v.mu.Lock()
	if v.state == StateRunning {
		v.endLocked(state)
	}
	v.mu.Unlock()
	v.in.Close()
	v.cmd.Process.Kill()
	<-v.done
}
