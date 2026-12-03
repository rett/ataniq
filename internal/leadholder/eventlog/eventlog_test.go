package eventlog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"ataniq/internal/leadholder/buildid"
)

func newDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openLog(t *testing.T, dir string, o Options) *Log {
	t.Helper()
	l, err := Open(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func mustAppend(t *testing.T, l *Log, k Kind, n EventName, f Fields) {
	t.Helper()
	if err := l.Append(k, n, f); err != nil {
		t.Fatal(err)
	}
}

func readAll(t *testing.T, dir string) []Event {
	t.Helper()
	ev, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func fileMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode()
}

func TestOpenCreatesPrivateFile(t *testing.T) {
	dir := newDir(t)
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	l := openLog(t, dir, Options{})
	if m := fileMode(t, filepath.Join(dir, FileName)); m != 0o600 {
		t.Fatalf("file mode %v, want 0600", m)
	}
	mustAppend(t, l, KindHolder, EventStart, Fields{Role: "proj/lead"})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// A second Open appends to the same file.
	l2 := openLog(t, dir, Options{})
	mustAppend(t, l2, KindHolder, EventExit, Fields{})
	ev := readAll(t, dir)
	if len(ev) != 2 || ev[0].Event != EventStart || ev[1].Event != EventExit {
		t.Fatalf("events %+v", ev)
	}
	if ev[1].Seq != 1 {
		t.Fatalf("sequence restarts with a process: got %d", ev[1].Seq)
	}
}

func TestSequenceRestartsAndStartEventCarriesTheRunStart(t *testing.T) {
	dir := newDir(t)
	clock := &fakeClock{t: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
	for run, epoch := range []string{"e1", "e2"} {
		l := openLog(t, dir, Options{Clock: clock.now})
		mustAppend(t, l, KindHolder, EventStart, Fields{Epoch: epoch})
		mustAppend(t, l, KindHolder, EventExit, Fields{})
		if err := l.Close(); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	ev := readAll(t, dir)
	if len(ev) != 4 {
		t.Fatalf("%d events", len(ev))
	}
	seqs := []uint64{ev[0].Seq, ev[1].Seq, ev[2].Seq, ev[3].Seq}
	if !reflect.DeepEqual(seqs, []uint64{1, 2, 1, 2}) {
		t.Fatalf("sequence %v", seqs)
	}
	// Each run starts with a start event that has the time and the epoch,
	// which is how a restart is told from a gap.
	for _, i := range []int{0, 2} {
		if ev[i].Event != EventStart || ev[i].Time.IsZero() || ev[i].Epoch == "" {
			t.Errorf("event %d: %+v", i, ev[i])
		}
	}
	if !ev[2].Time.After(ev[0].Time) {
		t.Errorf("second start %v is not after the first %v", ev[2].Time, ev[0].Time)
	}
}

func TestOpenCreatedFileFixesUmask(t *testing.T) {
	dir := newDir(t)
	old := syscall.Umask(0o277)
	defer syscall.Umask(old)
	openLog(t, dir, Options{})
	if m := fileMode(t, filepath.Join(dir, FileName)); m != 0o600 {
		t.Fatalf("file mode %v, want 0600", m)
	}
}

func TestOpenRefusals(t *testing.T) {
	t.Run("folder mode", func(t *testing.T) {
		for _, m := range []os.FileMode{0o755, 0o750, 0o770, 0o701, 0o500, 0o700 | os.ModeSticky, 0o700 | os.ModeSetgid} {
			dir := newDir(t)
			if err := os.Chmod(dir, m); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, Options{}); !errors.Is(err, ErrUnsafe) {
				t.Errorf("mode %v: got %v, want ErrUnsafe", m, err)
			}
			if _, err := Read(dir); !errors.Is(err, ErrUnsafe) {
				t.Errorf("Read, mode %v: got %v, want ErrUnsafe", m, err)
			}
			os.Chmod(dir, 0o700)
			if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
				t.Errorf("mode %v: a file was created", m)
			}
		}
	})
	t.Run("folder is a symlink", func(t *testing.T) {
		real := newDir(t)
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(link, Options{}); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("got %v, want ErrUnsafe", err)
		}
	})
	t.Run("folder missing or a file", func(t *testing.T) {
		d := t.TempDir()
		if _, err := Open(filepath.Join(d, "none"), Options{}); err == nil {
			t.Fatal("missing folder accepted")
		}
		p := filepath.Join(d, "file")
		os.WriteFile(p, nil, 0o600)
		if _, err := Open(p, Options{}); err == nil {
			t.Fatal("a file as folder accepted")
		}
	})
	t.Run("file is a symlink", func(t *testing.T) {
		dir := newDir(t)
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir, Options{}); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("got %v, want ErrUnsafe", err)
		}
		if b, _ := os.ReadFile(target); string(b) != "keep\n" {
			t.Fatalf("symlink target was written: %q", b)
		}
		// A dangling symlink must not be followed to create the target.
		dir2 := newDir(t)
		dangling := filepath.Join(t.TempDir(), "absent")
		os.Symlink(dangling, filepath.Join(dir2, FileName))
		if _, err := Open(dir2, Options{}); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("dangling: got %v, want ErrUnsafe", err)
		}
		if _, err := os.Lstat(dangling); err == nil {
			t.Fatal("dangling symlink target was created")
		}
		// Read refuses a symlinked rotated file too.
		dir3 := newDir(t)
		os.Symlink(target, filepath.Join(dir3, RotatedName))
		if _, err := Read(dir3); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("Read: got %v, want ErrUnsafe", err)
		}
	})
	t.Run("file mode", func(t *testing.T) {
		dir := newDir(t)
		p := filepath.Join(dir, FileName)
		os.WriteFile(p, nil, 0o644)
		os.Chmod(p, 0o644)
		if _, err := Open(dir, Options{}); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("got %v, want ErrUnsafe", err)
		}
	})
	t.Run("file is a fifo", func(t *testing.T) {
		dir := newDir(t)
		if err := syscall.Mkfifo(filepath.Join(dir, FileName), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := Open(dir, Options{}); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, ErrUnsafe) {
				t.Fatalf("got %v, want ErrUnsafe", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Open blocked on a fifo")
		}
	})
	t.Run("rotated name is not a regular file", func(t *testing.T) {
		mk := map[string]func(t *testing.T, p string){
			"folder": func(t *testing.T, p string) {
				if err := os.Mkdir(p, 0o700); err != nil {
					t.Fatal(err)
				}
				os.WriteFile(filepath.Join(p, "keep"), []byte("x"), 0o600)
			},
			"symlink": func(t *testing.T, p string) {
				target := filepath.Join(t.TempDir(), "target")
				os.WriteFile(target, nil, 0o600)
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			},
			"dangling symlink": func(t *testing.T, p string) {
				if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), p); err != nil {
					t.Fatal(err)
				}
			},
			"fifo": func(t *testing.T, p string) {
				if err := syscall.Mkfifo(p, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		}
		for name, f := range mk {
			dir := newDir(t)
			f(t, filepath.Join(dir, RotatedName))
			if _, err := Open(dir, Options{}); !errors.Is(err, ErrUnsafe) {
				t.Errorf("%s: got %v, want ErrUnsafe", name, err)
			}
			if _, err := os.Lstat(filepath.Join(dir, FileName)); err == nil {
				t.Errorf("%s: a log file was created", name)
			}
		}
	})
	t.Run("rotated name is absent or a regular file", func(t *testing.T) {
		dir := newDir(t)
		openLog(t, dir, Options{}).Close() // absent
		os.WriteFile(filepath.Join(dir, RotatedName), []byte("old\n"), 0o600)
		l := openLog(t, dir, Options{}) // a regular file of the caller
		mustAppend(t, l, KindHolder, EventStart, Fields{})
	})
	t.Run("max bytes", func(t *testing.T) {
		for _, n := range []int64{-1, 1, MinMaxBytes - 1, MaxMaxBytes + 1} {
			if _, err := Open(newDir(t), Options{MaxBytes: n}); err == nil {
				t.Errorf("MaxBytes %d accepted", n)
			}
		}
	})
}

func TestOpenFlags(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	f := l.f.(*os.File)
	b, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", f.Fd()))
	if err != nil {
		t.Skip("no /proc fdinfo")
	}
	m := regexp.MustCompile(`flags:\s*([0-7]+)`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("no flags in %q", b)
	}
	var flags int
	fmt.Sscanf(string(m[1]), "%o", &flags)
	if flags&syscall.O_APPEND == 0 {
		t.Errorf("O_APPEND not set: %o", flags)
	}
	if flags&0o2000000 == 0 { // O_CLOEXEC
		t.Errorf("O_CLOEXEC not set: %o", flags)
	}
	if flags&syscall.O_NONBLOCK != 0 {
		t.Errorf("O_NONBLOCK left set: %o", flags)
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(1500 * time.Microsecond)
	return c.t
}

func TestClockAndLineShape(t *testing.T) {
	dir := newDir(t)
	zone := time.FixedZone("far", 5*3600+1800)
	c := &fakeClock{t: time.Date(2026, 3, 4, 5, 6, 7, 123456789, zone)}
	l := openLog(t, dir, Options{Clock: c.now})
	exit := 3
	yes, no := true, false
	mustAppend(t, l, KindHolder, EventExit, Fields{
		Role: "proj/lead", Epoch: "e7", ExitStatus: &exit,
		StreamEnded: &yes, TUIExited: &yes, TreeGone: &no,
	})
	mustAppend(t, l, KindOwnerDecision, EventResize, Fields{Cols: 120, Rows: 40})
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines: %q", lines)
	}
	if !regexp.MustCompile(`^\{"time":"2026-03-03T23:36:07\.12495678[0-9]Z","seq":1,"kind":"holder","event":"exit","role":"proj/lead","epoch":"e7","exit_status":3,"stream_ended":true,"tui_exited":true,"tree_gone":false\}$`).MatchString(lines[0]) {
		t.Errorf("line 1: %s", lines[0])
	}
	if !regexp.MustCompile(`^\{"time":"2026-03-03T23:36:07\.12645678[0-9]Z","seq":2,"kind":"owner-decision","event":"resize","cols":120,"rows":40\}$`).MatchString(lines[1]) {
		t.Errorf("line 2: %s", lines[1])
	}
	ev := readAll(t, dir)
	if got, want := ev[0].Time, time.Date(2026, 3, 3, 23, 36, 7, 124956789, time.UTC); !got.Equal(want) {
		// the fake clock steps before each reading
		t.Errorf("time %v, want %v", got, want)
	}
	if ev[0].ExitStatus == nil || *ev[0].ExitStatus != 3 || ev[0].TreeGone == nil || *ev[0].TreeGone {
		t.Errorf("fields did not round-trip: %+v", ev[0])
	}
}

func TestEventNamesAndKinds(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	kinds := []Kind{KindProviderReport, KindAtaniqObservation, KindOwnerDecision, KindHolder}
	names := []EventName{EventStart, EventExit, EventAttach, EventDetach, EventWriterChange, EventResize,
		EventState, EventInject, EventRefusal, EventCounters, EventCheckMismatch, EventResync, EventKeyHeld}
	wantNames := "start exit attach detach writer-change resize state inject refusal counters check-mismatch resync key-held"
	var got []string
	for _, n := range names {
		got = append(got, string(n))
	}
	if strings.Join(got, " ") != wantNames {
		t.Fatalf("event names %v", got)
	}
	for _, k := range kinds {
		for _, n := range names {
			mustAppend(t, l, k, n, Fields{})
		}
	}
	if n := len(readAll(t, dir)); n != len(kinds)*len(names) {
		t.Fatalf("read %d events", n)
	}
	for _, bad := range []struct {
		k Kind
		n EventName
	}{{"", EventStart}, {KindHolder, ""}, {"holder ", EventStart}, {KindHolder, "keystroke"}, {"other", EventExit}} {
		if err := l.Append(bad.k, bad.n, Fields{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q %q: got %v", bad.k, bad.n, err)
		}
	}
	if s := l.Stats(); s.Invalid != 5 || s.Written != uint64(len(kinds)*len(names)) {
		t.Fatalf("stats %+v", s)
	}
}

func TestRotation(t *testing.T) {
	dir := newDir(t)
	const max = MinMaxBytes
	c := &fakeClock{t: time.Unix(0, 0)}
	l := openLog(t, dir, Options{MaxBytes: max, Clock: c.now})
	f := Fields{Role: "proj/lead", ClientName: "console", ClientCommand: strings.Repeat("x", 300), Reason: "normal"}
	const total = 400 // about 160 KiB: several rotations
	for i := 0; i < total; i++ {
		mustAppend(t, l, KindHolder, EventAttach, f)
		var sum int64
		for _, n := range []string{FileName, RotatedName} {
			if st, err := os.Stat(filepath.Join(dir, n)); err == nil {
				if st.Size() > max {
					t.Fatalf("%s is %d bytes, over the cap %d", n, st.Size(), max)
				}
				sum += st.Size()
			}
		}
		if sum > 2*max {
			t.Fatalf("total %d over twice the cap", sum)
		}
	}
	if s := l.Stats(); s.Rotations < 3 || s.Written != total {
		t.Fatalf("stats %+v", s)
	}
	for _, n := range []string{FileName, RotatedName} {
		if m := fileMode(t, filepath.Join(dir, n)); m != 0o600 {
			t.Errorf("%s mode %v", n, m)
		}
		// No split line: every line of both files is a whole event.
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if len(b) == 0 || b[len(b)-1] != '\n' {
			t.Errorf("%s does not end in a newline", n)
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\n'}) {
			if !bytes.HasPrefix(line, []byte(`{"time":`)) || !bytes.HasSuffix(line, []byte(`}`)) {
				t.Errorf("%s: split line %q", n, line)
			}
		}
	}
	ev := readAll(t, dir)
	if len(ev) == 0 || ev[len(ev)-1].Seq != total {
		t.Fatalf("last event %+v", ev[len(ev)-1])
	}
	for i := 1; i < len(ev); i++ {
		if ev[i].Seq != ev[i-1].Seq+1 {
			t.Fatalf("sequence jumps %d -> %d at %d (events are lost or reordered)", ev[i-1].Seq, ev[i].Seq, i)
		}
	}
	if ev[0].Seq == 1 {
		t.Fatal("nothing was rotated out")
	}
}

func TestRotationReplacesOlderFile(t *testing.T) {
	dir := newDir(t)
	// A stale rotated file, even a read-only one, is replaced.
	old := filepath.Join(dir, RotatedName)
	os.WriteFile(old, []byte("stale\n"), 0o400)
	l := openLog(t, dir, Options{MaxBytes: MinMaxBytes})
	f := Fields{ClientCommand: strings.Repeat("y", 400)}
	for i := 0; i < 200; i++ {
		mustAppend(t, l, KindHolder, EventAttach, f)
	}
	b, _ := os.ReadFile(old)
	if bytes.Contains(b, []byte("stale")) {
		t.Fatal("the older rotated file was not replaced")
	}
	if _, err := Read(dir); err != nil {
		t.Fatal(err)
	}
}

func TestFileOverTheCapAtOpenIsRotatedAtOpen(t *testing.T) {
	dir := newDir(t)
	line := `{"time":"2026-01-01T00:00:00Z","seq":1,"kind":"holder","event":"start"}` + "\n"
	big := strings.Repeat(line, 3*MinMaxBytes/len(line))
	os.WriteFile(filepath.Join(dir, FileName), []byte(big), 0o600)
	os.WriteFile(filepath.Join(dir, RotatedName), []byte("older\n"), 0o600)
	l := openLog(t, dir, Options{MaxBytes: MinMaxBytes})
	// Before any Append: the old file is the rotated one, whole, and the
	// current file is new and empty.
	if b, _ := os.ReadFile(filepath.Join(dir, RotatedName)); string(b) != big {
		t.Fatal("the old file was not rotated whole at Open")
	}
	if st, err := os.Stat(filepath.Join(dir, FileName)); err != nil || st.Size() != 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("current file after Open: %v %v", st, err)
	}
	if s := l.Stats(); s.Rotations != 1 {
		t.Fatalf("stats %+v", s)
	}
	mustAppend(t, l, KindHolder, EventExit, Fields{})
	if st, _ := os.Stat(filepath.Join(dir, FileName)); st.Size() == 0 || st.Size() > MinMaxBytes {
		t.Fatalf("file is %d bytes", st.Size())
	}
	// The rotated file is not cut. The next rotation replaces it, and the
	// total is under twice the cap again.
	for i := 0; i < 2*MinMaxBytes/len(line); i++ {
		mustAppend(t, l, KindHolder, EventResize, Fields{Cols: i})
	}
	var total int64
	for _, n := range []string{FileName, RotatedName} {
		st, err := os.Stat(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
	}
	if total > 2*MinMaxBytes {
		t.Fatalf("total %d bytes, over twice the cap", total)
	}
}

func TestFileAtTheCapAtOpenIsNotRotated(t *testing.T) {
	dir := newDir(t)
	os.WriteFile(filepath.Join(dir, FileName), nil, 0o600)
	os.Truncate(filepath.Join(dir, FileName), MinMaxBytes) // exactly the cap
	l := openLog(t, dir, Options{MaxBytes: MinMaxBytes})
	if s := l.Stats(); s.Rotations != 0 {
		t.Fatalf("stats %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, RotatedName)); err == nil {
		t.Fatal("rotated at the cap")
	}
}

func TestConcurrentAppendsInSequenceOrder(t *testing.T) {
	for _, max := range []int64{DefaultMaxBytes, MinMaxBytes} {
		t.Run(fmt.Sprint(max), func(t *testing.T) {
			dir := newDir(t)
			l := openLog(t, dir, Options{MaxBytes: max})
			const workers, each = 8, 150
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func(w int) {
					defer wg.Done()
					for i := 0; i < each; i++ {
						if err := l.Append(KindHolder, EventResize, Fields{ClientPID: w + 1, Cols: i + 1, Rows: 24, ClientCommand: strings.Repeat("c", 200)}); err != nil {
							t.Error(err)
							return
						}
					}
				}(w)
			}
			wg.Wait()
			ev := readAll(t, dir)
			if len(ev) == 0 || ev[len(ev)-1].Seq != workers*each {
				t.Fatalf("got %d events", len(ev))
			}
			next := map[int]int{}
			for i, e := range ev {
				if i > 0 && (e.Seq != ev[i-1].Seq+1 || e.Time.Before(ev[i-1].Time)) {
					t.Fatalf("out of order at %d: seq %d after %d", i, e.Seq, ev[i-1].Seq)
				}
				// Each worker's own events keep their order.
				if prev := next[e.ClientPID]; e.Cols <= prev {
					t.Fatalf("worker %d: %d after %d", e.ClientPID, e.Cols, prev)
				}
				next[e.ClientPID] = e.Cols
			}
			if max == DefaultMaxBytes && len(ev) != workers*each {
				t.Fatalf("lost events: %d", len(ev))
			}
		})
	}
}

func TestOversizeEventRefused(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	l.maxEvent = 300
	mustAppend(t, l, KindHolder, EventStart, Fields{Role: "r"})
	big := Fields{Counters: map[string]uint64{}}
	for i := 0; i < 20; i++ {
		big.Counters[fmt.Sprintf("counter-with-a-long-name-%02d", i)] = 1
	}
	err := l.Append(KindHolder, EventCounters, big)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
	mustAppend(t, l, KindHolder, EventExit, Fields{})
	ev := readAll(t, dir)
	if len(ev) != 2 || ev[0].Event != EventStart || ev[1].Event != EventExit {
		t.Fatalf("events %+v", ev)
	}
	if ev[1].Seq != 3 {
		t.Fatalf("the refused event should leave a gap in the sequence, got %d", ev[1].Seq)
	}
	if s := l.Stats(); s.TooLarge != 1 || s.Written != 2 {
		t.Fatalf("stats %+v", s)
	}
}

// worst builds a Fields with every cap reached by the most expensive bytes.
func worst() Fields {
	ctl := func(n int) string { return strings.Repeat("\x00", n) }
	exit, yes := -2147483648, true
	f := Fields{
		Role: ctl(MaxRole), Epoch: ctl(MaxEpoch), ClientName: ctl(MaxClientName),
		ClientPID: 1<<62 - 1, ClientCommand: ctl(MaxCommandLine), Cols: 1<<62 - 1, Rows: 1<<62 - 1,
		Reason: ctl(MaxReason), State: ctl(MaxState), Digest: ctl(MaxDigest),
		MessageID: ctl(MaxMessageID), Sender: ctl(MaxSender), Outcome: ctl(MaxOutcome),
		CommandID: ctl(MaxCommandID), Build: ctl(MaxBuild),
		ExitStatus: &exit, StreamEnded: &yes, TUIExited: &yes, TreeGone: &yes,
		Counters: map[string]uint64{},
	}
	for i := 0; i < 2*MaxGuardCodes; i++ {
		f.Guard = append(f.Guard, ctl(MaxGuardCode))
	}
	for i := 0; i < 2*MaxCounters; i++ {
		f.Counters[fmt.Sprintf("%02d%s", i, strings.Repeat("n", MaxCounterName))] = 1<<64 - 1
	}
	return f
}

// TestTheLongestBuildTokenIsKept: the start event keeps the longest valid
// build token whole, its revision at the end included, and the field is cut
// only past it.
func TestTheLongestBuildTokenIsKept(t *testing.T) {
	long := buildid.Identity{Module: strings.Repeat("m", buildid.MaxModule), Version: strings.Repeat("v", buildid.MaxVersion),
		Revision: strings.Repeat("a", buildid.MaxRevision-1) + "f", Modified: true}
	if err := long.Validate(); err != nil {
		t.Fatal(err)
	}
	// The reviewer's case: a valid 282-byte token, which lost 26 characters
	// of its revision at a cap of 256 bytes.
	mid := buildid.Identity{Module: strings.Repeat("m", 162), Version: strings.Repeat("v", 50), Revision: long.Revision}
	if len(mid.Token()) != 282 {
		t.Fatalf("the token is %d bytes", len(mid.Token()))
	}
	if MaxBuild != buildid.MaxToken || len(long.Token()) != buildid.MaxToken {
		t.Fatalf("MaxBuild %d, MaxToken %d, the longest token %d bytes", MaxBuild, buildid.MaxToken, len(long.Token()))
	}
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	for _, id := range []buildid.Identity{long, mid} {
		mustAppend(t, l, KindHolder, EventStart, Fields{Role: "scratch/one", Epoch: "3", Build: id.Token()})
	}
	ev := readAll(t, dir)
	if len(ev) != 2 || ev[0].Build != long.Token() || ev[1].Build != mid.Token() {
		t.Fatalf("events %+v", ev)
	}
	if s := l.Stats(); s.Truncated != 0 {
		t.Fatalf("stats %+v", s)
	}
}

func TestWorstCaseEventFits(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	mustAppend(t, l, KindProviderReport, EventCheckMismatch, worst())
	st, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("worst-case event: %d bytes of %d", st.Size(), MaxEventBytes)
	// Leave room for growth: a field added later must not push the
	// worst case near the cap without someone noticing here. The margin
	// was a quarter of the cap until the build token (463 bytes, kept
	// whole) was counted here; the worst case is now 12738 bytes.
	if st.Size() > MaxEventBytes*4/5 {
		t.Fatalf("worst case is %d bytes, over four fifths of the %d cap", st.Size(), MaxEventBytes)
	}
}

func TestStringCaps(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	long := func(n int) string { return strings.Repeat("a", n+100) }
	mustAppend(t, l, KindHolder, EventAttach, Fields{
		Role: long(MaxRole), Epoch: long(MaxEpoch), ClientName: long(MaxClientName),
		ClientCommand: long(MaxCommandLine), Reason: long(MaxReason), State: long(MaxState), Digest: long(MaxDigest),
	})
	e := readAll(t, dir)[0]
	for name, c := range map[string][2]any{
		"role": {e.Role, MaxRole}, "epoch": {e.Epoch, MaxEpoch}, "client": {e.ClientName, MaxClientName},
		"command": {e.ClientCommand, MaxCommandLine}, "reason": {e.Reason, MaxReason},
		"state": {e.State, MaxState}, "digest": {e.Digest, MaxDigest},
	} {
		if got := len(c[0].(string)); got != c[1].(int) {
			t.Errorf("%s: %d bytes, want %d", name, got, c[1])
		}
	}
	if s := l.Stats(); s.Truncated != 7 {
		t.Fatalf("stats %+v", s)
	}
	// The cut falls on a character boundary and the string stays valid.
	for _, r := range []string{"é", "€", "😀"} {
		d := newDir(t)
		l2 := openLog(t, d, Options{})
		for pad := 0; pad < 4; pad++ {
			s := strings.Repeat("a", MaxCommandLine-pad-1) + strings.Repeat(r, 4)
			mustAppend(t, l2, KindHolder, EventAttach, Fields{ClientCommand: s})
		}
		for _, e := range readAll(t, d) {
			if !utf8.ValidString(e.ClientCommand) || len(e.ClientCommand) > MaxCommandLine || strings.Contains(e.ClientCommand, "\uFFFD") {
				t.Errorf("%q: bad cut %q", r, e.ClientCommand)
			}
		}
	}
	// Invalid UTF-8 is replaced, not passed on or inflated.
	d := newDir(t)
	l3 := openLog(t, d, Options{})
	mustAppend(t, l3, KindHolder, EventAttach, Fields{ClientName: "a\xff\xfe\xfdb"})
	if got := readAll(t, d)[0].ClientName; got != "a\uFFFDb" {
		t.Fatalf("got %q", got)
	}
}

func TestControlCharactersAreEscaped(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	mustAppend(t, l, KindHolder, EventAttach, Fields{
		ClientName: "a\nb\rc\x1b[31m\x00\x7f\u2028<&>", ClientCommand: "cmd\n{\"seq\":99}\n",
		Reason: "x\ny z", Counters: map[string]uint64{"a\nb": 1},
	})
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	if bytes.Count(raw, []byte{'\n'}) != 1 || raw[len(raw)-1] != '\n' {
		t.Fatalf("an embedded newline split the line: %q", raw)
	}
	for _, b := range raw[:len(raw)-1] {
		if b < 0x20 {
			t.Fatalf("raw control byte %#x in %q", b, raw)
		}
	}
	if bytes.Contains(raw, []byte{0x1b}) || bytes.Contains(raw, []byte("\u2028")) {
		t.Fatalf("unescaped control or separator in %q", raw)
	}
	e := readAll(t, dir)[0]
	if e.ClientName != "a\nb\rc\x1b[31m\x00\x7f\u2028<&>" {
		t.Fatalf("round trip: %q", e.ClientName)
	}
	if e.Seq != 1 {
		t.Fatalf("an injected record changed the sequence: %+v", e)
	}
	if e.Reason != "x_y_z" {
		t.Fatalf("code not restricted: %q", e.Reason)
	}
	if _, ok := e.Counters["a_b"]; !ok {
		t.Fatalf("counter name not restricted: %v", e.Counters)
	}
}

func TestCountersBounded(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	in := map[string]uint64{}
	for i := 0; i < MaxCounters+10; i++ {
		in[fmt.Sprintf("c%03d", i)] = uint64(i)
	}
	in[strings.Repeat("k", MaxCounterName+50)] = 7
	mustAppend(t, l, KindHolder, EventCounters, Fields{Counters: in})
	e := readAll(t, dir)[0]
	if len(e.Counters) != MaxCounters {
		t.Fatalf("%d counters kept, want %d", len(e.Counters), MaxCounters)
	}
	// The first names in sorted order are kept: the choice is deterministic.
	if _, ok := e.Counters["c000"]; !ok {
		t.Fatalf("counters %v", e.Counters)
	}
	for k := range e.Counters {
		if len(k) > MaxCounterName {
			t.Fatalf("name of %d bytes", len(k))
		}
	}
	if s := l.Stats(); s.CountersDropped == 0 {
		t.Fatalf("drops not counted: %+v", s)
	}
	if len(in) != MaxCounters+11 {
		t.Fatal("the caller's map was changed")
	}
	// A negative number is not written.
	mustAppend(t, l, KindHolder, EventResize, Fields{Cols: -5, Rows: -1, ClientPID: -9})
	e = readAll(t, dir)[1]
	if e.Cols != 0 || e.Rows != 0 || e.ClientPID != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestInjectionRecordAndCommandID(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	in := Fields{
		MessageID: "msg:01J8ZK3-ab", Sender: "proj/lead", Outcome: "accepted",
		Guard: []string{"idle=yes", "prompt=ready", "queue=0"}, CommandID: "cmd-0001", Digest: "sha256:ab12",
	}
	mustAppend(t, l, KindAtaniqObservation, EventInject, in)
	in.Guard[0] = "changed"
	e := readAll(t, dir)[0]
	want := []string{"idle=yes", "prompt=ready", "queue=0"}
	if e.MessageID != "msg:01J8ZK3-ab" || e.Sender != "proj/lead" || e.Outcome != "accepted" ||
		e.CommandID != "cmd-0001" || !reflect.DeepEqual(e.Guard, want) {
		t.Fatalf("%+v", e)
	}
	if s := l.Stats(); s != (Stats{Written: 1}) {
		t.Fatalf("stats %+v", s)
	}
}

func TestInjectionRecordFieldsAreCodes(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	spoken := "hunter2 typed by the owner\n\x1b[31m"
	long := func(n int) string { return strings.Repeat("a", n+10) }
	mustAppend(t, l, KindAtaniqObservation, EventInject, Fields{
		MessageID: long(MaxMessageID), Sender: long(MaxSender), Outcome: long(MaxOutcome),
		CommandID: long(MaxCommandID), Guard: []string{spoken, long(MaxGuardCode)},
	})
	e := readAll(t, dir)[0]
	for name, c := range map[string]struct {
		got string
		max int
	}{
		"MessageID": {e.MessageID, MaxMessageID}, "Sender": {e.Sender, MaxSender},
		"Outcome": {e.Outcome, MaxOutcome}, "CommandID": {e.CommandID, MaxCommandID},
		"Guard[1]": {e.Guard[1], MaxGuardCode},
	} {
		if len(c.got) != c.max {
			t.Errorf("%s has %d bytes, want %d", name, len(c.got), c.max)
		}
	}
	if strings.ContainsAny(e.Guard[0], " \n\x1b[") || len(e.Guard[0]) != len(spoken) {
		t.Fatalf("text kept in a code: %q", e.Guard[0])
	}
	if s := l.Stats(); s.Truncated != 5 || s.Sanitized != 1 {
		t.Fatalf("stats %+v", s)
	}
}

func TestGuardListIsBoundedAndCounted(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	var g []string
	for i := 0; i < MaxGuardCodes+5; i++ {
		g = append(g, fmt.Sprintf("g%02d", i))
	}
	mustAppend(t, l, KindHolder, EventInject, Fields{Guard: g})
	e := readAll(t, dir)[0]
	if len(e.Guard) != MaxGuardCodes || e.Guard[0] != "g00" || e.Guard[MaxGuardCodes-1] != fmt.Sprintf("g%02d", MaxGuardCodes-1) {
		t.Fatalf("%v", e.Guard)
	}
	if s := l.Stats(); s.GuardDropped != 5 {
		t.Fatalf("stats %+v", s)
	}
	if len(g) != MaxGuardCodes+5 {
		t.Fatal("the caller's slice was changed")
	}
}

func TestCounterNamesThatCollideKeepTheFirst(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	p := strings.Repeat("p", MaxCounterName)
	mustAppend(t, l, KindHolder, EventCounters, Fields{Counters: map[string]uint64{
		"a b": 1<<64 - 1, "a_b": 5, // both are "a_b" once sanitised
		p + "x": 7, p + "y": 9, // both are cut to the same 64 bytes
		"other": 3,
	}})
	e := readAll(t, dir)[0]
	want := map[string]uint64{"a_b": 1<<64 - 1, p: 7, "other": 3}
	if !reflect.DeepEqual(e.Counters, want) {
		t.Fatalf("counters %v, want %v", e.Counters, want)
	}
	if s := l.Stats(); s.CountersDropped != 2 {
		t.Fatalf("stats %+v", s)
	}
}

func TestCallerPointersAreCopied(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	st := 4
	mustAppend(t, l, KindHolder, EventExit, Fields{ExitStatus: &st})
	st = 9
	if e := readAll(t, dir)[0]; *e.ExitStatus != 4 {
		t.Fatalf("%d", *e.ExitStatus)
	}
}

// flaky is a sink that fails while fail is set, after writing partial bytes.
type flaky struct {
	*os.File
	fail    bool
	partial int
}

func (f *flaky) Write(p []byte) (int, error) {
	if !f.fail {
		return f.File.Write(p)
	}
	n := min(f.partial, len(p))
	if n > 0 {
		f.File.Write(p[:n])
	}
	return n, syscall.ENOSPC
}

func TestWriteErrorIsCountedAndLogRecovers(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	fl := &flaky{File: l.f.(*os.File), partial: 25}
	l.f = fl
	mustAppend(t, l, KindHolder, EventStart, Fields{})
	fl.fail = true
	err := l.Append(KindHolder, EventAttach, Fields{ClientName: "lost"})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("got %v", err)
	}
	fl.partial = 0
	if err := l.Append(KindHolder, EventAttach, Fields{ClientName: "lost2"}); err == nil {
		t.Fatal("no error while the disk is full")
	}
	if s := l.Stats(); s.WriteErrors != 2 || s.Written != 1 {
		t.Fatalf("stats %+v", s)
	}
	fl.fail = false // the disk recovers
	mustAppend(t, l, KindHolder, EventDetach, Fields{ClientName: "ok"})
	mustAppend(t, l, KindHolder, EventExit, Fields{})
	ev, err := Read(dir)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("the torn fragment should be reported: %v", err)
	}
	var seqs []uint64
	for _, e := range ev {
		seqs = append(seqs, e.Seq)
	}
	if !reflect.DeepEqual(seqs, []uint64{1, 4, 5}) {
		t.Fatalf("sequences %v: the lost events must leave a gap", seqs)
	}
	if ev[1].ClientName != "ok" {
		t.Fatalf("%+v", ev[1])
	}
}

func TestOpenAfterTornTail(t *testing.T) {
	dir := newDir(t)
	p := filepath.Join(dir, FileName)
	os.WriteFile(p, []byte(`{"time":"2026-01-01T00:00:00Z","seq":1,"kind":"holder","event":"start"}`+"\n"+`{"time":"2026-01-01`), 0o600)
	l := openLog(t, dir, Options{})
	mustAppend(t, l, KindHolder, EventExit, Fields{})
	ev, err := Read(dir)
	if !errors.Is(err, ErrCorrupt) || len(ev) != 2 || ev[1].Event != EventExit {
		t.Fatalf("%v %+v", err, ev)
	}
}

func TestCloseAndSync(t *testing.T) {
	dir := newDir(t)
	l := openLog(t, dir, Options{})
	mustAppend(t, l, KindHolder, EventExit, Fields{})
	if err := l.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(KindHolder, EventExit, Fields{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v", err)
	}
	if err := l.Sync(); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v", err)
	}
	if err := l.Close(); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v", err)
	}
	if n := len(readAll(t, dir)); n != 1 {
		t.Fatalf("%d events", n)
	}
}

func TestReadBounds(t *testing.T) {
	t.Run("empty folder", func(t *testing.T) {
		ev, err := Read(newDir(t))
		if err != nil || len(ev) != 0 {
			t.Fatalf("%v %v", ev, err)
		}
	})
	t.Run("bad lines", func(t *testing.T) {
		dir := newDir(t)
		good := `{"time":"2026-01-01T00:00:00Z","seq":%d,"kind":"holder","event":"start"}` + "\n"
		var b strings.Builder
		fmt.Fprintf(&b, good, 1)
		b.WriteString("not json\n")
		b.WriteString("{}\n")
		b.WriteString(`{"time":"2026-01-01T00:00:00Z","seq":0,"kind":"holder","event":"start"}` + "\n")
		b.WriteString(`{"seq":3,"kind":"holder","event":"start","role":"` + strings.Repeat("r", MaxEventBytes) + `"}` + "\n")
		b.WriteString(strings.Repeat("q", 3*MaxEventBytes) + "\n")
		fmt.Fprintf(&b, good, 2)
		os.WriteFile(filepath.Join(dir, FileName), []byte(b.String()), 0o600)
		ev, err := Read(dir)
		if !errors.Is(err, ErrCorrupt) {
			t.Fatalf("got %v", err)
		}
		if len(ev) != 2 || ev[0].Seq != 1 || ev[1].Seq != 2 {
			t.Fatalf("%+v", ev)
		}
	})
	t.Run("order of the two files", func(t *testing.T) {
		dir := newDir(t)
		line := `{"time":"2026-01-01T00:00:00Z","seq":%d,"kind":"holder","event":"start"}` + "\n"
		os.WriteFile(filepath.Join(dir, RotatedName), []byte(fmt.Sprintf(line, 1)+fmt.Sprintf(line, 2)), 0o600)
		os.WriteFile(filepath.Join(dir, FileName), []byte(fmt.Sprintf(line, 3)), 0o600)
		ev := readAll(t, dir)
		if len(ev) != 3 || ev[0].Seq != 1 || ev[2].Seq != 3 {
			t.Fatalf("%+v", ev)
		}
	})
	t.Run("a file over the read bound", func(t *testing.T) {
		dir := newDir(t)
		f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		line := `{"time":"2026-01-01T00:00:00Z","seq":1,"kind":"holder","event":"start"}` + "\n"
		f.WriteString(line)
		f.Truncate(MaxReadBytes + 5)
		f.Close()
		ev, err := Read(dir)
		if !errors.Is(err, ErrTooLarge) || len(ev) != 1 {
			t.Fatalf("%v %v", err, ev)
		}
	})
}

// failAfter yields data and then fails with err instead of the end of data.
type failAfter struct {
	data []byte
	err  error
}

func (r *failAfter) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestScanEventsKeepsAReadError(t *testing.T) {
	boom := errors.New("boom")
	good := `{"time":"2026-01-01T00:00:00Z","seq":1,"kind":"holder","event":"start"}` + "\n"
	cases := map[string]struct {
		data    string
		skipped int
		events  int
	}{
		"after an over-long line":      {good + strings.Repeat("x", 3*MaxEventBytes), 1, 1},
		"after a line and its newline": {good, 0, 1},
		"in the middle of a line":      {good + `{"time":`, 1, 1},
	}
	for name, c := range cases {
		var ev []Event
		sk, err := scanEvents(&failAfter{data: []byte(c.data), err: boom}, &ev)
		if !errors.Is(err, boom) || sk != c.skipped || len(ev) != c.events {
			t.Errorf("%s: skipped %d, %d events, error %v", name, sk, len(ev), err)
		}
	}
	// The end of the data is not an error.
	var ev []Event
	sk, err := scanEvents(&failAfter{data: []byte(good + strings.Repeat("x", 3*MaxEventBytes)), err: io.EOF}, &ev)
	if err != nil || sk != 1 || len(ev) != 1 {
		t.Errorf("EOF after an over-long line: skipped %d, %d events, error %v", sk, len(ev), err)
	}
}

func TestReadOpensReadOnly(t *testing.T) {
	dir := newDir(t)
	openLog(t, dir, Options{}).Close()
	dfd, err := openDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(dfd)
	f, err := openFile(dfd, FileName, openRead)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fl, err := fcntlFlags(f)
	if err != nil {
		t.Skip("no F_GETFL")
	}
	if fl&syscall.O_ACCMODE != syscall.O_RDONLY || fl&syscall.O_APPEND != 0 {
		t.Errorf("flags %o: not read-only", fl)
	}
	if _, err := f.Write([]byte("x")); err == nil {
		t.Error("write to a file opened for Read")
	}
	if fl&syscall.O_NONBLOCK != 0 {
		t.Errorf("O_NONBLOCK left set: %o", fl)
	}
}

func fcntlFlags(f *os.File) (int, error) {
	r, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETFL, 0)
	if e != 0 {
		return 0, e
	}
	return int(r), nil
}

// --- Design case H14: no keystroke and no output text can be logged. ---

// bannedWords are fragments of a field name that would carry input or output.
var bannedWords = []string{"text", "input", "output", "key", "byte", "screen", "data", "payload", "content", "paste", "stdin", "stdout", "frame", "line", "raw", "body", "message", "msg"}

// nameIsReviewed lists string fields whose name has a banned word in it and
// that a reviewer has accepted: MessageID is an identifier (a code of at most
// MaxMessageID bytes), not message text.
var nameIsReviewed = map[string]bool{"MessageID": true}

// checkType returns the problems with typ and every type reachable from it.
func checkType(typ reflect.Type, path string, seen map[reflect.Type]bool) []string {
	var bad []string
	switch typ.Kind() {
	case reflect.Interface:
		return append(bad, path+": interface type")
	case reflect.Slice, reflect.Array:
		if typ.Elem().Kind() == reflect.Uint8 {
			return append(bad, path+": byte slice or array")
		}
		if typ.Kind() == reflect.Slice && typ.Elem().Kind() == reflect.String {
			return nil // a list of codes (Fields.Guard); the frozen list names it
		}
		return append(bad, path+": slice or array of something but strings")
	case reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Complex64, reflect.Complex128, reflect.Float32, reflect.Float64:
		return append(bad, path+": "+typ.Kind().String())
	case reflect.Pointer:
		return checkType(typ.Elem(), path, seen)
	case reflect.Map:
		if typ.Key().Kind() != reflect.String {
			bad = append(bad, path+": map key is not a string")
		}
		return append(bad, checkType(typ.Elem(), path+"[]", seen)...)
	case reflect.Struct:
		if typ == reflect.TypeOf(time.Time{}) || seen[typ] {
			return nil
		}
		seen[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if !f.IsExported() && !f.Anonymous {
				bad = append(bad, path+"."+f.Name+": unexported field")
				continue
			}
			names := []string{strings.ToLower(f.Name), strings.ToLower(f.Tag.Get("json"))}
			if nameIsReviewed[f.Name] && f.Type.Kind() == reflect.String {
				names = nil
			}
			for _, n := range names {
				for _, w := range bannedWords {
					if strings.Contains(n, w) {
						bad = append(bad, fmt.Sprintf("%s.%s: name %q is like %q", path, f.Name, n, w))
					}
				}
			}
			bad = append(bad, checkType(f.Type, path+"."+f.Name, seen)...)
		}
	}
	return bad
}

func TestH14ExportedFieldSetCarriesNoInputOrOutput(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf(Event{}), reflect.TypeOf(Fields{})} {
		if bad := checkType(typ, typ.Name(), map[reflect.Type]bool{}); len(bad) > 0 {
			t.Errorf("%s:\n%s", typ.Name(), strings.Join(bad, "\n"))
		}
	}
	// Only string-kinded scalars and small numbers are allowed.
	typ := reflect.TypeOf(Fields{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		t.Logf("field %-14s %-18s %s", f.Name, f.Type, f.Tag.Get("json"))
	}
}

func TestH14TheCheckCatchesWhatItShouldCatch(t *testing.T) {
	cases := map[string]any{
		"bytes":      struct{ Role []byte }{},
		"byte array": struct{ Role [4]byte }{},
		"text name":  struct{ ScreenText string }{},
		"input":      struct{ UserInput string }{},
		"output":     struct{ Output string }{},
		"keys":       struct{ Keys string }{},
		"json tag": struct {
			Role string `json:"key_pressed"`
		}{},
		"any":             struct{ Extra any }{},
		"any map":         struct{ Extra map[string]any }{},
		"nested":          struct{ Inner struct{ Data []byte } }{},
		"pointer":         struct{ P *struct{ Bytes []byte } }{},
		"string map":      struct{ M map[string][]byte }{},
		"slice":           struct{ L []int }{},
		"string array":    struct{ L [3]string }{},
		"slice of slices": struct{ L [][]string }{},
		"unexported":      struct{ hidden string }{},
	}
	for name, v := range cases {
		typ := reflect.TypeOf(v)
		if bad := checkType(typ, name, map[reflect.Type]bool{}); len(bad) == 0 {
			t.Errorf("%s: not caught", name)
		}
	}
}

func TestH14AppendTakesNoFreeFormValue(t *testing.T) {
	m, ok := reflect.TypeOf(&Log{}).MethodByName("Append")
	if !ok {
		t.Fatal("no Append")
	}
	want := []reflect.Type{reflect.TypeOf(&Log{}), reflect.TypeOf(Kind("")), reflect.TypeOf(EventName("")), reflect.TypeOf(Fields{})}
	if m.Type.NumIn() != len(want) {
		t.Fatalf("Append takes %v", m.Type)
	}
	for i, w := range want {
		if m.Type.In(i) != w {
			t.Errorf("Append parameter %d is %v, want %v", i, m.Type.In(i), w)
		}
	}
	// No exported method of Log takes bytes, a reader or an empty interface.
	lt := reflect.TypeOf(&Log{})
	for i := 0; i < lt.NumMethod(); i++ {
		mt := lt.Method(i)
		for j := 1; j < mt.Type.NumIn(); j++ {
			switch k := mt.Type.In(j); {
			case k.Kind() == reflect.Interface, k.Kind() == reflect.Slice, k == reflect.TypeOf(""):
				t.Errorf("%s takes %v", mt.Name, k)
			}
		}
	}
}

// frozenField is one reviewed field: its name, its type and its JSON tag.
type frozenField struct{ name, typ, tag string }

// reviewedEvent and reviewedFields are the whole field set of the log line,
// reviewed for design case H14. A field added to Event or Fields fails
// TestH14FieldSetIsReviewed until it is added here on purpose, by a reviewer
// who has checked that it takes no input bytes and no screen text. The order
// is the order of the struct.
var reviewedEvent = []frozenField{
	{"Time", "time.Time", `json:"time"`},
	{"Seq", "uint64", `json:"seq"`},
	{"Kind", "eventlog.Kind", `json:"kind"`},
	{"Event", "eventlog.EventName", `json:"event"`},
	{"Fields", "eventlog.Fields", ``},
}

var reviewedFields = []frozenField{
	{"Role", "string", `json:"role,omitempty"`},
	{"Epoch", "string", `json:"epoch,omitempty"`},
	{"ClientName", "string", `json:"client,omitempty"`},
	{"ClientPID", "int", `json:"client_pid,omitempty"`},
	{"ClientCommand", "string", `json:"client_cmd,omitempty"`},
	{"Cols", "int", `json:"cols,omitempty"`},
	{"Rows", "int", `json:"rows,omitempty"`},
	{"Reason", "string", `json:"reason,omitempty"`},
	{"State", "string", `json:"state,omitempty"`},
	{"Counters", "map[string]uint64", `json:"counters,omitempty"`},
	{"Digest", "string", `json:"digest,omitempty"`},
	{"MessageID", "string", `json:"message_id,omitempty"`},
	{"Sender", "string", `json:"sender,omitempty"`},
	{"Outcome", "string", `json:"outcome,omitempty"`},
	{"Guard", "[]string", `json:"guard,omitempty"`},
	{"CommandID", "string", `json:"command_id,omitempty"`},
	{"ExitStatus", "*int", `json:"exit_status,omitempty"`},
	{"StreamEnded", "*bool", `json:"stream_ended,omitempty"`},
	{"TUIExited", "*bool", `json:"tui_exited,omitempty"`},
	{"TreeGone", "*bool", `json:"tree_gone,omitempty"`},
	{"Build", "string", `json:"build,omitempty"`},
	{"DevLaunchMode", "bool", `json:"dev_launch,omitempty"`},
	{"WaiverSHA256", "string", `json:"waiver_digest,omitempty"`},
}

// diffFields returns every difference between the exported fields of typ and
// the reviewed list: a field that is not listed, a listed field that is gone
// and a changed type or tag.
func diffFields(typ reflect.Type, want []frozenField) []string {
	var bad []string
	have := map[string]frozenField{}
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		have[f.Name] = frozenField{f.Name, f.Type.String(), string(f.Tag)}
	}
	listed := map[string]bool{}
	for _, w := range want {
		listed[w.name] = true
		h, ok := have[w.name]
		switch {
		case !ok:
			bad = append(bad, fmt.Sprintf("%s: reviewed field %s is gone", typ.Name(), w.name))
		case h != w:
			bad = append(bad, fmt.Sprintf("%s.%s is %s %s, reviewed as %s %s", typ.Name(), w.name, h.typ, h.tag, w.typ, w.tag))
		}
	}
	for i := 0; i < typ.NumField(); i++ {
		if n := typ.Field(i).Name; !listed[n] {
			bad = append(bad, fmt.Sprintf("%s.%s %s is not in the reviewed set", typ.Name(), n, typ.Field(i).Type))
		}
	}
	if typ.NumField() != len(want) && len(bad) == 0 {
		bad = append(bad, fmt.Sprintf("%s has %d fields, %d reviewed", typ.Name(), typ.NumField(), len(want)))
	}
	return bad
}

func TestH14FieldSetIsReviewed(t *testing.T) {
	for _, c := range []struct {
		typ  reflect.Type
		want []frozenField
	}{
		{reflect.TypeOf(Event{}), reviewedEvent},
		{reflect.TypeOf(Fields{}), reviewedFields},
	} {
		for _, p := range diffFields(c.typ, c.want) {
			t.Error(p)
		}
	}
}

func TestH14TheFrozenListCanFail(t *testing.T) {
	want := []frozenField{
		{"Role", "string", `json:"role"`},
		{"Pid", "int", `json:"pid"`},
	}
	cases := map[string]any{
		"same": struct {
			Role string `json:"role"`
			Pid  int    `json:"pid"`
		}{},
		"a new field with a harmless name": struct {
			Role   string `json:"role"`
			Pid    int    `json:"pid"`
			Detail string `json:"detail"`
		}{},
		"a changed type": struct {
			Role string `json:"role"`
			Pid  int64  `json:"pid"`
		}{},
		"a changed tag": struct {
			Role string `json:"role"`
			Pid  int    `json:"process"`
		}{},
		"a removed field": struct {
			Role string `json:"role"`
		}{},
		"a renamed field": struct {
			Role string `json:"role"`
			PID  int    `json:"pid"`
		}{},
	}
	for name, v := range cases {
		bad := diffFields(reflect.TypeOf(v), want)
		if (name == "same") != (len(bad) == 0) {
			t.Errorf("%s: problems %v", name, bad)
		}
	}
}

// --- The stamp: the two facts of a dev launch build, on every line. ---

func TestStampOnEveryLine(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	t.Run("EveryLineCarriesIt", func(t *testing.T) {
		dir := newDir(t)
		l := openLog(t, dir, Options{Stamp: Stamp{DevLaunchMode: true, WaiverSHA256: digest}})
		mustAppend(t, l, KindHolder, EventStart, Fields{Role: "proj/lead"})
		mustAppend(t, l, KindHolder, EventState, Fields{State: "x", Digest: "other"})
		mustAppend(t, l, KindOwnerDecision, EventResize, Fields{Cols: 120, Rows: 40})
		evs := readAll(t, dir)
		if len(evs) != 3 {
			t.Fatalf("%d events, want 3", len(evs))
		}
		for _, e := range evs {
			if !e.DevLaunchMode || e.WaiverSHA256 != digest {
				t.Errorf("event %d (%s) has dev_launch %v, waiver_digest %q", e.Seq, e.Event, e.DevLaunchMode, e.WaiverSHA256)
			}
		}
		if evs[1].Digest != "other" {
			t.Errorf("the line's own digest is %q, want it kept", evs[1].Digest)
		}
	})
	t.Run("ACallerCannotSetItOnALine", func(t *testing.T) {
		dir := newDir(t)
		l := openLog(t, dir, Options{})
		mustAppend(t, l, KindHolder, EventStart, Fields{DevLaunchMode: true, WaiverSHA256: digest})
		raw, err := os.ReadFile(filepath.Join(dir, FileName))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("dev_launch")) || bytes.Contains(raw, []byte("waiver_digest")) {
			t.Errorf("a log without a stamp wrote %s", raw)
		}
	})
	t.Run("AbsentWithoutAStamp", func(t *testing.T) {
		dir := newDir(t)
		l := openLog(t, dir, Options{})
		mustAppend(t, l, KindHolder, EventStart, Fields{Role: "proj/lead"})
		raw, err := os.ReadFile(filepath.Join(dir, FileName))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("dev_launch")) || bytes.Contains(raw, []byte("waiver_digest")) {
			t.Errorf("a log without a stamp wrote %s", raw)
		}
	})
	t.Run("OneWithoutTheOtherIsRefused", func(t *testing.T) {
		for name, s := range map[string]Stamp{"flag only": {DevLaunchMode: true}, "digest only": {WaiverSHA256: digest}} {
			if l, err := Open(newDir(t), Options{Stamp: s}); err == nil {
				l.Close()
				t.Errorf("%s: Open accepted it", name)
			}
		}
	})
	t.Run("DigestIsACodeAndCapped", func(t *testing.T) {
		dir := newDir(t)
		l := openLog(t, dir, Options{Stamp: Stamp{DevLaunchMode: true, WaiverSHA256: "a b\n" + strings.Repeat("c", 200)}})
		mustAppend(t, l, KindHolder, EventStart, Fields{})
		got := readAll(t, dir)[0].WaiverSHA256
		if len(got) != MaxDigest || strings.ContainsAny(got, " \n") {
			t.Errorf("waiver_digest %q, want %d bytes of code characters", got, MaxDigest)
		}
	})
	t.Run("WorstCaseLineStillFits", func(t *testing.T) {
		dir := newDir(t)
		l := openLog(t, dir, Options{Stamp: Stamp{DevLaunchMode: true, WaiverSHA256: strings.Repeat("d", 4*MaxDigest)}})
		mustAppend(t, l, KindHolder, EventStart, worst())
	})
}
