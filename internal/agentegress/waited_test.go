package agentegress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitTest is a clock whose time stands still until the test moves it.
type waitTest struct {
	*WaitClock
	t    *testing.T
	time time.Time
	log  []string
}

func newWaitTest(t *testing.T) *waitTest {
	w := &waitTest{t: t, time: time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)}
	w.WaitClock = NewWaitClock(t.TempDir(), func(line string) { w.log = append(w.log, line) })
	w.now = func() time.Time { return w.time }
	return w
}

// wants checks what a reader gets at the time of the clock and, for a question that
// is open, an hour later.
func (w *waitTest) wants(want time.Duration, open bool) {
	w.t.Helper()
	later := want
	if open {
		later += time.Hour
	}
	for at, want := range map[time.Time]time.Duration{w.time: want, w.time.Add(time.Hour): later} {
		if got, err := Waited(w.folder, at); err != nil || got != want {
			w.t.Errorf("at %v: %v (%v), want %v", at, got, err, want)
		}
	}
}

func TestWaitClock(t *testing.T) {
	w := newWaitTest(t)
	w.wants(0, false)
	w.change(1)
	w.wants(0, true)
	w.time = w.time.Add(3 * time.Second)
	w.wants(3*time.Second, true)
	w.change(1) // two at once count once
	w.time = w.time.Add(4 * time.Second)
	w.change(-1)
	w.wants(7*time.Second, true)
	w.time = w.time.Add(5 * time.Second)
	w.change(-1)
	w.wants(12*time.Second, false)
	w.time = w.time.Add(time.Minute)
	w.wants(12*time.Second, false)
	w.change(1)
	w.time = w.time.Add(1500 * time.Millisecond)
	w.wants(13500*time.Millisecond, true)
	b, err := os.ReadFile(w.folder + "/waited")
	if want := `{"waited_ms":12000,"open_since":"2001-02-03T04:06:18Z"}` + "\n"; err != nil || string(b) != want {
		t.Errorf("the file has %q (%v), want %q", b, err, want)
	}

	// The computer's clock is set back in the middle of a question.
	w.time = w.time.Add(-24 * time.Hour)
	w.reads(12 * time.Second)
	w.change(-1)
	w.wants(12*time.Second, false)
	if len(w.log) != 0 {
		t.Errorf("the log: %q", w.log)
	}
}

func (w *waitTest) reads(want time.Duration) {
	w.t.Helper()
	if got, err := Waited(w.folder, w.time); err != nil || got != want {
		w.t.Errorf("%v (%v), want %v", got, err, want)
	}
}

// The clock runs while the question does, whatever its end is.
func TestWaitClockAroundAQuestion(t *testing.T) {
	w := newWaitTest(t)
	failure, before := errors.New("no"), time.Duration(0)
	ask := w.Around(func(_ context.Context, body []byte) ([]byte, error) {
		w.wants(before, true)
		if info, err := os.Lstat(w.folder + "/waited"); err != nil || info.Mode() != 0o600 {
			t.Errorf("the file: %v, %v", info, err)
		}
		w.time = w.time.Add(time.Second)
		if string(body) == "panic" {
			panic("x")
		}
		return body, failure
	})
	if got, err := ask(t.Context(), []byte("body")); string(got) != "body" || err != failure {
		t.Errorf("%q, %v", got, err)
	}
	w.wants(time.Second, false)
	if err := w.Reset(); err != nil {
		t.Error(err)
	}
	w.wants(0, false)
	before = time.Second
	func() {
		defer func() { recover() }()
		ask(t.Context(), []byte("panic"))
	}()
	w.wants(2*time.Second, false)
	if names, err := os.ReadDir(w.folder); err != nil || len(names) != 1 {
		t.Errorf("the folder has %v (%v)", names, err)
	}
}

// A file that cannot be written anew must not say for ever that a question is open.
func TestWaitClockThatCannotWrite(t *testing.T) {
	w := newWaitTest(t)
	w.change(1)
	if err := os.MkdirAll(w.folder+"/waited.new/x", 0o700); err != nil {
		t.Fatal(err)
	}
	w.change(-1)
	w.change(1)
	w.change(-1)
	w.wants(0, false)
	if len(w.log) != 1 || !strings.HasPrefix(w.log[0], "the time of the open questions cannot be kept: ") {
		t.Errorf("the log: %q", w.log)
	}
	if w.Reset() == nil {
		t.Error("Reset says nothing of a folder in the file's place")
	}
}

func TestWaitedRefuses(t *testing.T) {
	dir := t.TempDir()
	if got, err := Waited(dir+"/none", time.Now()); got != 0 || err != nil {
		t.Errorf("no folder: %v, %v", got, err)
	}
	file := filepath.Join(dir, "waited")
	for _, text := range []string{"", "{", `{"waited_ms":-1}`, `{"waited_ms":9223372036854775807}`, `{"waited_ms":"1"}`, `{"waited_ms":1}` + strings.Repeat(" ", waitedMax)} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Waited(dir, time.Now())
		if (err == nil) != strings.HasSuffix(text, " ") || err != nil && got != 0 {
			t.Errorf("%.40q: %v, %v", text, got, err)
		}
	}
	if err := errors.Join(os.Rename(file, dir+"/other"), os.Symlink("other", file)); err != nil {
		t.Fatal(err)
	}
	if got, err := Waited(dir, time.Now()); err == nil || got != 0 {
		t.Errorf("a link: %v, %v", got, err)
	}
}
