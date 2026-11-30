package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"ataniq/internal/terminalconsole/deskgrid"
)

// selfExe is the executable a renderer is started from: this process's own
// binary, through /proc, so that the broker runs no other program.
const selfExe = "/proc/self/exe"

// The restart cap of a lead's renderer: at most maxRestarts in restartWindow.
const (
	maxRestarts   = 3
	restartWindow = 10 * time.Minute
	// maxLog bounds what is kept of a renderer's log; the rest is read and dropped.
	maxLog = 4 << 10
)

// The states of a view, which the broker may show as they are. They are fixed
// texts: nothing a renderer wrote is ever one of them.
const (
	StateRunning     = "running"
	StateNoConfine   = "view unavailable: confinement missing"
	StateFailed      = "view failed"
	StateClosed      = "view closed"
	StateRestartsCap = "view failed: too many restarts"
)

// ErrRestartCap is returned when a lead's renderer has been started too often.
var ErrRestartCap = errors.New("renderer restarted too often")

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

	mu      sync.Mutex
	views   map[string]*View
	started map[string][]time.Time
}

// NewViews returns the broker's renderers manager.
func NewViews() *Views {
	return &Views{exe: selfExe, args: []string{renderArg}, now: time.Now, views: map[string]*View{}, started: map[string][]time.Time{}}
}

// Open returns the view of lead, starting its renderer at the given pane size
// if it has none running. A second Open of a lead with a running renderer
// returns that one: there is never more than one process for a lead. A lead
// whose renderer ended gets a new one, up to maxRestarts in restartWindow;
// after that Open returns ErrRestartCap and the view stays failed.
func (vs *Views) Open(lead string, rows, cols int) (*View, error) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	if v := vs.views[lead]; v != nil && !v.ended() {
		return v, nil
	}
	now := vs.now()
	recent := vs.started[lead][:0:0]
	for _, t := range vs.started[lead] {
		if now.Sub(t) < restartWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) > maxRestarts { // the first start is not a restart
		vs.started[lead] = recent
		return nil, ErrRestartCap
	}
	v, err := startView(vs.exe, vs.args, rows, cols)
	if err != nil {
		return nil, err
	}
	vs.started[lead] = append(recent, now)
	vs.views[lead] = v
	return v, nil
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
type View struct {
	cmd *exec.Cmd
	in  *os.File

	wmu sync.Mutex // one frame at a time into the pipe

	mu      sync.Mutex
	grid    *deskgrid.Grid
	state   string
	log     []byte
	done    chan struct{}
	updated chan struct{}
	closing bool
}

// startView starts one renderer: the executable with exactly three descriptors
// (stdin, stdout and stderr, each a pipe made for it), an empty environment
// and "/" as its folder. The broker marks the descriptors it inherited above
// stderr close-on-exec at startup (closeInheritedOnExec) and opens its own
// close-on-exec, so the renderer inherits no others, and the renderer checks
// that it received only its three pipes.
func startView(exe string, args []string, rows, cols int) (*View, error) {
	cmd, in, out, logr, err := spawn(exe, args)
	if err != nil {
		return nil, err
	}
	v := &View{cmd: cmd, in: in, state: StateRunning, done: make(chan struct{}), updated: make(chan struct{}, 1)}
	go v.readLog(logr)
	go v.readGrids(out)
	if err := v.Resize(rows, cols); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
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

// readGrids decodes grids until the renderer's output ends or breaks a rule,
// then waits for the process and sets the state from how it ended.
func (v *View) readGrids(r *os.File) {
	defer r.Close()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		g, err := deskgrid.DecodeGrid(br)
		if err != nil {
			break
		}
		v.mu.Lock()
		v.grid = g
		v.mu.Unlock()
		select {
		case v.updated <- struct{}{}:
		default:
		}
	}
	// A renderer that wrote a grid that breaks a rule is killed: its output is
	// no longer read, and it must not block on a full pipe.
	v.cmd.Process.Kill()
	io.Copy(io.Discard, br)
	err := v.cmd.Wait()
	v.mu.Lock()
	switch {
	case v.closing:
		v.state = StateClosed
	case exitCode(err) == renderNoConfine:
		v.state = StateNoConfine
	default:
		v.state = StateFailed
	}
	v.mu.Unlock()
	close(v.done)
	select {
	case v.updated <- struct{}{}:
	default:
	}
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

func (v *View) send(kind deskgrid.Kind, payload []byte) error {
	v.wmu.Lock()
	defer v.wmu.Unlock()
	return deskgrid.WriteFrame(v.in, kind, payload)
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

// Reset empties the picture.
func (v *View) Reset() error { return v.send(deskgrid.KindReset, nil) }

// Grid is the latest grid the renderer sent, or nil before the first.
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

// Close ends the renderer: its input is closed, which ends a healthy one, and
// the process is killed.
func (v *View) Close() {
	v.mu.Lock()
	v.closing = true
	v.mu.Unlock()
	v.in.Close()
	v.cmd.Process.Kill()
	<-v.done
}
