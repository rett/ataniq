package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"golang.org/x/sys/unix"
)

// The window is large enough for the console's full view, in which alone the
// keys reach the agent.
const windowCols, windowRows = 140, 40

// answerLimit is for everything that needs no start and no network.
const answerLimit = 20 * time.Second

// window is a terminal window of a user, with one program in it.
type window struct {
	pty   *os.File // the window's side
	cmd   *exec.Cmd
	ended chan struct{} // closed once the program has ended

	mu     sync.Mutex
	raw    []byte
	screen *vt.Emulator
}

// asked counts the questions of all windows: a new window still shows the
// answers that an earlier one got.
var asked int

// windowEnv is what a terminal gives every program in it.
var windowEnv = []string{"TERM=xterm-256color", "COLORTERM=truecolor", "LANG=C.UTF-8"}

// openWindow runs argv in a new window. The environment is env and nothing else.
// The window stays open until owner ends, which is t or the test around it.
func openWindow(t, owner *testing.T, env []string, argv ...string) *window {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal("no pseudo terminal: ", err)
	}
	w := &window{pty: os.NewFile(uintptr(fd), "ptmx"), ended: make(chan struct{}), screen: vt.NewEmulator(windowCols, windowRows)}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	err = errors.Join(err, unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0),
		unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: windowCols, Row: windowRows}))
	if err != nil {
		w.pty.Close()
		t.Fatal(err)
	}
	inside, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		w.pty.Close()
		t.Fatal(err)
	}
	defer inside.Close()
	w.cmd = exec.Command(argv[0], argv[1:]...)
	w.cmd.Env = env
	w.cmd.Stdin, w.cmd.Stdout, w.cmd.Stderr = inside, inside, inside
	w.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := w.cmd.Start(); err != nil {
		w.pty.Close()
		t.Fatal(err)
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 32<<10)
		for {
			n, err := w.pty.Read(buf)
			w.mu.Lock()
			w.raw = append(w.raw, buf[:n]...)
			w.screen.Write(buf[:n])
			w.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	// The program asks the terminal what it can do, and the emulator answers.
	go io.Copy(w.pty, w.screen)
	go func() {
		w.cmd.Wait()
		<-read // its last words
		close(w.ended)
	}()
	owner.Cleanup(func() { w.close(owner) })
	return w
}

// close closes the window, as a user does with the mouse, and waits for the end
// of the program in it.
func (w *window) close(t *testing.T) {
	t.Helper()
	w.pty.Close()
	select {
	case <-w.ended:
	case <-time.After(answerLimit):
		t.Errorf("the program in the window goes on after the window was closed")
		w.cmd.Process.Kill()
		<-w.ended
	}
	w.screen.Close()
}

// closesItself waits until the program in the window has ended well and has said
// words, and then closes the window.
func (w *window) closesItself(t *testing.T, words string) {
	t.Helper()
	if !until(t, answerLimit, w.hasEnded) {
		t.Errorf("the window stays open. %s", w.seen())
	} else if code := w.cmd.ProcessState.ExitCode(); code != 0 || !strings.Contains(w.said(), words) {
		t.Errorf("the window ends with status %d, and wants 0 and the words %q. %s", code, words, w.seen())
	}
	w.close(t)
}

func (w *window) hasEnded() bool {
	select {
	case <-w.ended:
		return true
	default:
		return false
	}
}

// text is what the window shows, and said all that the program ever wrote.
func (w *window) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.screen.String()
}

func (w *window) said() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.raw)
}

// seen is the window for the message of a failure.
func (w *window) seen() string {
	how := "The program in it runs."
	if w.hasEnded() {
		how = fmt.Sprintf("The program in it ended (%v).", w.cmd.ProcessState)
	}
	var rows []string
	for _, row := range strings.Split(w.text(), "\n") {
		if row = strings.TrimRight(row, " "); row != "" {
			rows = append(rows, "  | "+row)
		}
	}
	return how + " The window shows:\n" + strings.Join(rows, "\n")
}

// wait waits until the window shows what ok looks for.
func (w *window) wait(t *testing.T, limit time.Duration, what string, ok func(text string) bool) {
	t.Helper()
	found := false
	until(t, limit, func() bool {
		ended := w.hasEnded() // before the look, so that the last words count
		found = ok(w.text())
		return found || ended
	})
	if !found {
		t.Fatalf("the window never showed %s. %s", what, w.seen())
	}
}

func (w *window) waitText(t *testing.T, limit time.Duration, words string) {
	t.Helper()
	w.wait(t, limit, strconv.Quote(words), func(text string) bool { return strings.Contains(text, words) })
}

func (w *window) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := w.pty.WriteString(keys); err != nil {
		t.Fatalf("typing: %v. %s", err, w.seen())
	}
}

// The keys of the console as a terminal sends them.
const (
	keyEnter    = "\r"
	keysToClose = "\x1cq" // Ctrl+\ and q
)

// toAgent waits until the window passes keys to the agent: it drops earlier
// ones.
func (w *window) toAgent(t *testing.T) {
	t.Helper()
	w.waitText(t, answerLimit, " is running · ")
}

// ask types a question to the stand-in and returns its answer.
func (w *window) ask(t *testing.T, limit time.Duration, question string) string {
	t.Helper()
	asked++
	token := "q" + strconv.Itoa(asked)
	w.press(t, token+" "+question+keyEnter)
	answer := ""
	w.wait(t, limit, "an answer to "+strconv.Quote(question), func(text string) bool {
		for _, row := range strings.Split(text, "\n") {
			var ok bool
			if answer, ok = strings.CutPrefix(row, "="+token+" "); ok {
				answer = strings.TrimSpace(answer)
				return true
			}
		}
		return false
	})
	return answer
}

var standinReady = regexp.MustCompile(`stand-in ([0-9a-f]{8}) is ready`)

// standinID waits for the first line of the stand-in and returns its number,
// which is another one in each process.
func standinID(t *testing.T, w *window, limit time.Duration) string {
	t.Helper()
	id := ""
	w.wait(t, limit, "the first line of the stand-in", func(text string) bool {
		if m := standinReady.FindStringSubmatch(text); m != nil {
			id = m[1]
		}
		return id != ""
	})
	return id
}

// until asks ok again and again, for limit at most. It ends before the time of
// the whole test does, because a test that Go ends for its time cleans nothing
// up.
func until(t *testing.T, limit time.Duration, ok func() bool) bool {
	end := time.Now().Add(limit)
	if last, has := t.Deadline(); has && last.Add(-time.Minute).Before(end) {
		end = last.Add(-time.Minute)
	}
	for {
		switch {
		case ok():
			return true
		case time.Now().After(end):
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
