package agentegress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/localjobs"
)

// HelperFolder is the folder of what the network helper of an agent keeps for
// itself, below the user's runtime folder. Config.Folder is another one, because
// the sandbox has that.
func HelperFolder(runtime, agent string) string {
	return filepath.Join(runtime, "ataniq", "helper", agent)
}

// PhoneFolder is the folder of the service that brings the questions of all agents
// to the user, below the user's runtime folder. Whoever reaches the socket in it can
// ask in the name of any agent, so no sandbox may have it.
func PhoneFolder(runtime string) string { return filepath.Join(runtime, "ataniq", "phone") }

const (
	waitedFile = "waited"
	waitedMax  = 1 << 10
)

// waited is what the file holds.
type waited struct {
	// Milliseconds is the time with a question open, up to OpenSince if that is
	// there.
	Milliseconds int64 `json:"waited_ms"`
	// OpenSince is since when at least one question has been open.
	OpenSince *time.Time `json:"open_since,omitempty"`
}

// WaitClock keeps the time in which at least one question of an agent is open. It
// writes it to a file in the agent's HelperFolder each time a question opens or
// closes, for Waited.
type WaitClock struct {
	folder string
	log    func(line string)
	now    func() time.Time

	mu    sync.Mutex
	watch *localjobs.Stopwatch
	open  int
	since time.Time // of OpenSince
	last  time.Time // the latest time seen

	failed bool // the log has a line
}

// NewWaitClock makes a clock for an existing folder that only the user can write
// to. log gets one line when the file cannot be written.
func NewWaitClock(folder string, log func(line string)) *WaitClock {
	// The time of the day, without Go's own clock, is the one that the reader has.
	now := func() time.Time { return time.Now().Round(0) }
	return &WaitClock{folder: folder, log: log, now: now, watch: localjobs.NewStopwatch(now())}
}

// Reset removes the file of an earlier helper. Call it before the first question,
// and only when no other helper can still serve the agent.
func (w *WaitClock) Reset() error {
	for _, name := range []string{waitedFile, waitedFile + ".new"} {
		if err := os.Remove(filepath.Join(w.folder, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("agentegress: %w", err)
		}
	}
	return nil
}

// Around is ask, a Config.Ask, with the clock running for as long as it takes.
func (w *WaitClock) Around(ask func(context.Context, []byte) ([]byte, error)) func(context.Context, []byte) ([]byte, error) {
	return func(ctx context.Context, body []byte) ([]byte, error) {
		w.change(1)
		defer w.change(-1)
		return ask(ctx, body)
	}
}

// change counts a question that opens (1) or closes (-1).
func (w *WaitClock) change(by int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// A clock that is set back must not take away what was waited already.
	if now := w.now(); now.After(w.last) {
		w.last = now
	}
	if w.open += by; by > 0 {
		w.watch.Ask(w.last)
		if w.open == 1 {
			w.since = w.last
		}
	} else {
		w.watch.Answer(w.last)
	}
	is := waited{Milliseconds: w.watch.Waited(w.last).Milliseconds()}
	if w.open > 0 {
		since := w.since.UTC()
		is = waited{w.watch.Waited(w.since).Milliseconds(), &since}
	}
	if err := w.write(is); err != nil {
		// What is left would say that a question is open for ever.
		os.Remove(filepath.Join(w.folder, waitedFile))
		if !w.failed { // the agent causes each of these
			w.failed = true
			w.log(fmt.Sprintf("the time of the open questions cannot be kept: %v", err))
		}
	}
}

func (w *WaitClock) write(is waited) error {
	data, err := json.Marshal(is)
	if err != nil {
		return err
	}
	file := filepath.Join(w.folder, waitedFile)
	os.Remove(file + ".new")
	f, err := os.OpenFile(file+".new", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// Waited reads for how long until now at least one question of an agent has been
// open since its helper was started. folder is the agent's HelperFolder. Without a
// file that is no time. A question that was open when the helper was killed stays
// open here until the next start.
func Waited(folder string, now time.Time) (time.Duration, error) {
	f, err := os.OpenFile(filepath.Join(folder, waitedFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("agentegress: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, waitedMax))
	if err != nil {
		return 0, fmt.Errorf("agentegress: %w", err)
	}
	var is waited
	if err := json.Unmarshal(data, &is); err != nil || is.Milliseconds < 0 || is.Milliseconds > math.MaxInt64/int64(2*time.Millisecond) {
		return 0, fmt.Errorf("agentegress: %s does not hold a time", f.Name())
	}
	sum := time.Duration(is.Milliseconds) * time.Millisecond
	if is.OpenSince != nil {
		sum += min(max(now.Sub(*is.OpenSince), 0), math.MaxInt64/2)
	}
	return sum, nil
}
