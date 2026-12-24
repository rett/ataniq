//go:build linux && (ataniq_canary || ataniq_devlaunch)

package screenrec

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/inject/screen"
	"ataniq/internal/terminalconsole/sessionpane"
)

// clock is a fake clock that tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Unix(1_700_000_000, 0)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// logs collects the recorder's log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// rec is a recorder over a folder that does not exist yet, in a temporary
// parent.
type rec struct {
	t     *testing.T
	r     *Recorder
	dir   string
	clock *clock
	log   *logs
}

func newRec(t *testing.T, tweak func(*Config)) *rec {
	t.Helper()
	x := &rec{t: t, dir: filepath.Join(t.TempDir(), DirName), clock: newClock(), log: &logs{}}
	cfg := Config{Now: x.clock.now, Logf: x.log.logf}
	if tweak != nil {
		tweak(&cfg)
	}
	x.r = New(cfg)
	return x
}

func (x *rec) open() {
	x.t.Helper()
	if err := x.r.Open(x.dir); err != nil {
		x.t.Fatal(err)
	}
}

func (x *rec) read(name string) string {
	x.t.Helper()
	b, err := os.ReadFile(filepath.Join(x.dir, name))
	if err != nil {
		x.t.Fatal(err)
	}
	return string(b)
}

func (x *rec) names() []string {
	x.t.Helper()
	ents, err := os.ReadDir(x.dir)
	if err != nil {
		x.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func (x *rec) lines(name string) []map[string]any {
	x.t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(x.read(name)))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			x.t.Fatalf("%s: a line is not JSON: %v: %q", name, err, sc.Text())
		}
		out = append(out, m)
	}
	return out
}

func sample(text string) screen.Snapshot {
	return screen.Snapshot{
		Text: text, Cols: 40, Rows: 3, CursorX: 2, CursorY: 1, CursorHidden: false, AltScreen: true,
		Title: "✳ sample <title> & more",
		Faint: []screen.Span{{Row: 1, From: 2, To: 9}},
	}
}

// fixture is the fixture format of internal/inject/screen/testdata, read the
// way its replay test reads it.
type fixture struct {
	Source       string `json:"source"`
	Description  string `json:"description"`
	Cols         int    `json:"cols"`
	Rows         int    `json:"rows"`
	CursorX      int    `json:"cursor_x"`
	CursorY      int    `json:"cursor_y"`
	CursorHidden bool   `json:"cursor_hidden"`
	AltScreen    bool   `json:"alt_screen"`
	Title        string `json:"title"`
	Faint        []struct {
		Row  int `json:"row"`
		From int `json:"from"`
		To   int `json:"to"`
	} `json:"faint"`
}

func (f fixture) snapshot(text string) screen.Snapshot {
	s := screen.Snapshot{
		Text: text, Cols: f.Cols, Rows: f.Rows, CursorX: f.CursorX, CursorY: f.CursorY,
		CursorHidden: f.CursorHidden, AltScreen: f.AltScreen, Title: f.Title,
	}
	for _, sp := range f.Faint {
		s.Faint = append(s.Faint, screen.Span{Row: sp.Row, From: sp.From, To: sp.To})
	}
	return s
}

// The folder is made 0700 and every file 0600; README.txt says the files are
// raw; nothing but the fixed names is in the folder.
func TestOpenMakesAPrivateFolderWithTheReadme(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	x.r.Screen(sample("one"))
	x.r.Title("a title")
	x.r.OSC7501([]byte("state=idle"))
	x.r.Close()
	fi, err := os.Lstat(x.dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder: %v %v", fi, err)
	}
	for _, n := range x.names() {
		fi, err := os.Lstat(filepath.Join(x.dir, n))
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", n, fi, err)
		}
	}
	want := []string{"0001.json", "0001.txt", ReadmeName, OSCName, TitlesName}
	if got := x.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	if !strings.Contains(x.read(ReadmeName), "raw, scrub before use; do not commit") {
		t.Fatalf("README.txt: %s", x.read(ReadmeName))
	}
	if len(x.log.all()) != 0 {
		t.Errorf("log lines: %v", x.log.all())
	}
}

// Open makes a new folder: one that exists, or a link at the name, is refused
// and nothing is written through it.
func TestOpenRefusesAnExistingFolderOrALink(t *testing.T) {
	x := newRec(t, nil)
	if err := os.Mkdir(x.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := x.r.Open(x.dir); err == nil {
		t.Fatal("an existing folder was opened")
	}
	if ents, _ := os.ReadDir(x.dir); len(ents) != 0 {
		t.Fatalf("written into the existing folder: %v", ents)
	}
	if !x.r.Stopped() {
		t.Error("a failed Open left the recorder taking items")
	}

	y := newRec(t, nil)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, y.dir); err != nil {
		t.Fatal(err)
	}
	err := y.r.Open(y.dir)
	if err == nil {
		t.Fatal("a link was opened")
	}
	if strings.Contains(err.Error(), y.dir) || strings.Contains(err.Error(), target) {
		t.Errorf("the error names a path: %v", err)
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Fatalf("written through the link: %v", ents)
	}
	for _, bad := range []string{"", "relative/record", "/a/../record", "/"} {
		if err := New(Config{}).Open(bad); err == nil {
			t.Errorf("Open(%q) passed", bad)
		}
	}
}

// openFolderFD opens the folder dir for OpenAt and closes it at the end.
func openFolderFD(t *testing.T, dir string) int {
	t.Helper()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return fd
}

// stillOpen fails the test when fd was closed.
func stillOpen(t *testing.T, fd int) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		t.Fatalf("the caller's descriptor: %v", err)
	}
}

// OpenAt makes the folder in the folder its descriptor names, also when that
// folder was renamed and another put at its path, with the files and modes of
// Open, and leaves the caller's descriptor open.
func TestOpenAtMakesTheFolderInTheDescriptorsFolder(t *testing.T) {
	base := t.TempDir()
	checked, moved := filepath.Join(base, "checked"), filepath.Join(base, "moved")
	if err := os.Mkdir(checked, 0o700); err != nil {
		t.Fatal(err)
	}
	fd := openFolderFD(t, checked)
	if err := os.Rename(checked, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(checked, 0o700); err != nil {
		t.Fatal(err)
	}
	x := newRec(t, nil)
	x.dir = filepath.Join(moved, DirName)
	if err := x.r.OpenAt(fd, DirName); err != nil {
		t.Fatal(err)
	}
	x.r.Title("a title")
	x.r.Close()
	stillOpen(t, fd)
	if ents, _ := os.ReadDir(checked); len(ents) != 0 {
		t.Fatalf("written in the folder now at the path: %v", ents)
	}
	fi, err := os.Lstat(x.dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder: %v %v", fi, err)
	}
	want := []string{ReadmeName, OSCName, TitlesName}
	if got := x.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	for _, n := range want {
		fi, err := os.Lstat(filepath.Join(x.dir, n))
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", n, fi, err)
		}
	}
	if !strings.Contains(x.read(TitlesName), "a title") {
		t.Fatalf("titles: %s", x.read(TitlesName))
	}
}

// OpenAt refuses a name that is not one entry, a name that exists and a
// descriptor that is not a folder; each refusal stops the recorder, makes
// nothing and leaves the caller's descriptor open.
func TestOpenAtRefuses(t *testing.T) {
	parent := t.TempDir()
	fd := openFolderFD(t, parent)
	if err := os.Mkdir(filepath.Join(parent, "there"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(parent, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", ".", "..", "sub/record", "/record", "record/", "rec\x00ord", "there"} {
		r := New(Config{})
		if err := r.OpenAt(fd, bad); err == nil {
			t.Errorf("OpenAt(%q) passed", bad)
		}
		if !r.Stopped() {
			t.Errorf("OpenAt(%q) failed and left the recorder taking items", bad)
		}
		stillOpen(t, fd)
	}
	if got := dirNames(t, parent); !reflect.DeepEqual(got, []string{"sub", "there"}) {
		t.Fatalf("the parent holds %v", got)
	}
	if got := dirNames(t, filepath.Join(parent, "sub")); len(got) != 0 {
		t.Fatalf("made below sub: %v", got)
	}
	if got := dirNames(t, filepath.Join(parent, "there")); len(got) != 0 {
		t.Fatalf("written in the existing folder: %v", got)
	}

	file := filepath.Join(parent, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ffd, err := unix.Open(file, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(ffd) })
	r := New(Config{})
	if err := r.OpenAt(ffd, DirName); err == nil {
		t.Fatal("OpenAt on a file's descriptor passed")
	}
	stillOpen(t, ffd)
	if _, err := os.Lstat(filepath.Join(parent, DirName)); err == nil {
		t.Fatal("a folder was made beside the file")
	}
	if err := r.OpenAt(fd, DirName); err == nil {
		t.Fatal("a second open after a failed one passed")
	}
}

// dirNames lists the names in dir, sorted.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// One pair per distinct screen, in order, named by a counter, in the fixture
// format: the text with a final newline, the fields of the snapshot, "source":
// "recorded", an empty description and no "want".
func TestPairsForDistinctScreensOnly(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	a, b := sample("first row\n  ask anything\nlast"), sample("other\n\nrows")
	b.CursorHidden, b.AltScreen, b.Faint, b.Title = true, false, nil, ""
	for _, s := range []screen.Snapshot{a, a, b, b, a} {
		x.r.Screen(s)
	}
	x.r.Close()
	want := []string{"0001.json", "0001.txt", "0002.json", "0002.txt", "0003.json", "0003.txt", ReadmeName, OSCName, TitlesName}
	if got := x.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	for i, s := range []screen.Snapshot{a, b, a} {
		name := fmt.Sprintf("%04d", i+1)
		text := x.read(name + ".txt")
		if text != s.Text+"\n" {
			t.Errorf("%s.txt %q, want the text and a newline", name, text)
		}
		raw := x.read(name + ".json")
		var keys map[string]any
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			t.Fatal(err)
		}
		var got []string
		for k := range keys {
			got = append(got, k)
		}
		sort.Strings(got)
		wantKeys := []string{"alt_screen", "cols", "cursor_hidden", "cursor_x", "cursor_y", "description", "faint", "rows", "source", "title"}
		if !reflect.DeepEqual(got, wantKeys) {
			t.Errorf("%s.json keys %v, want %v", name, got, wantKeys)
		}
		if keys["source"] != SourceRecorded || keys["description"] != "" {
			t.Errorf("%s.json source %v description %v", name, keys["source"], keys["description"])
		}
		if f, ok := keys["faint"].([]any); !ok || f == nil {
			t.Errorf("%s.json faint is not a list: %v", name, keys["faint"])
		}
		var f fixture
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		snap := f.snapshot(strings.TrimSuffix(text, "\n"))
		if len(s.Faint) == 0 {
			s.Faint = nil
		}
		if !reflect.DeepEqual(snap, s) {
			t.Errorf("%s read back\n got %+v\nwant %+v", name, snap, s)
		}
		if !strings.HasPrefix(raw, "{\n \"source\": \"recorded\",\n \"description\": \"\",\n") {
			t.Errorf("%s.json is not laid out as the fixtures are: %q", name, raw)
		}
		if s.Title != "" && !strings.Contains(raw, s.Title) {
			t.Errorf("%s.json does not hold the title as it is (< and & unescaped): %q", name, raw)
		}
	}
}

// The pairs stop at MaxPairs: the pair that would pass it is not written, one
// line goes to LIMIT.txt and one to the log, and the titles and payloads go on
// being recorded. Screen takes no more pairs and a look takes no snapshot.
func TestPairLimitStopsPairsOnly(t *testing.T) {
	x := newRec(t, func(c *Config) { c.MaxPairs = 3 })
	x.open()
	for i := 0; i < 6; i++ {
		x.r.Screen(sample(fmt.Sprintf("screen %d", i)))
	}
	deadline := time.Now().Add(10 * time.Second)
	for x.r.takesPairs() {
		if time.Now().After(deadline) {
			t.Fatal("the pairs did not stop")
		}
		time.Sleep(time.Millisecond)
	}
	p := &fakePane{cols: 40, rows: 5, title: "after the limit", text: "after"}
	var w watcher
	w.look(x.r, p.screen, true)
	if p.snaps != 0 {
		t.Errorf("%d snapshots after the pairs stopped", p.snaps)
	}
	x.r.OSC7501([]byte("state=idle"))
	x.r.Close()
	if _, err := os.Lstat(filepath.Join(x.dir, "0004.txt")); err == nil {
		t.Fatal("a fourth pair was written")
	}
	if _, err := os.Lstat(filepath.Join(x.dir, "0003.json")); err != nil {
		t.Fatal("the third pair is missing")
	}
	lim := x.read(LimitName)
	if strings.Count(lim, "\n") != 1 || !strings.HasPrefix(lim, "screens stopped: 3 screens") {
		t.Fatalf("LIMIT.txt %q", lim)
	}
	if x.r.Stopped() {
		t.Error("the recording stopped")
	}
	if l := x.log.all(); len(l) != 1 || !strings.Contains(l[0], "no more screens") || strings.Contains(l[0], x.dir) {
		t.Errorf("log %q", l)
	}
	if titles := x.lines(TitlesName); len(titles) != 1 || titles[0]["title"] != "after the limit" {
		t.Errorf("titles after the limit: %v", titles)
	}
	if osc := x.lines(OSCName); len(osc) != 1 || osc[0]["payload"] != "state=idle" {
		t.Errorf("payloads after the limit: %v", osc)
	}
}

// OnLog is given the kind of each line, in the order of the lines: the end of
// the screens, then the stop at the byte bound.
func TestOnLogGivesTheKindOfEachLine(t *testing.T) {
	var mu sync.Mutex
	var kinds []LogKind
	x := newRec(t, func(c *Config) {
		c.MaxPairs, c.MaxBytes = 2, 4096
		c.OnLog = func(k LogKind) {
			mu.Lock()
			defer mu.Unlock()
			kinds = append(kinds, k)
		}
	})
	x.open()
	for i := 0; i < 3; i++ {
		x.r.Screen(sample(fmt.Sprintf("screen %d", i)))
	}
	deadline := time.Now().Add(10 * time.Second)
	for x.r.takesPairs() {
		if time.Now().After(deadline) {
			t.Fatal("the pairs did not stop")
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 10; i++ {
		x.r.OSC7501([]byte(strings.Repeat("p", 1000)))
	}
	x.r.Close()
	mu.Lock()
	got := append([]LogKind(nil), kinds...)
	mu.Unlock()
	if want := []LogKind{LogScreensEnded, LogStopped}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds %v, want %v", got, want)
	}
	if l := x.log.all(); len(l) != 2 || !strings.Contains(l[0], "no more screens") || !strings.Contains(l[1], "stopped") {
		t.Fatalf("log %q", l)
	}
}

// The bytes stop at MaxBytes, README.txt and LIMIT.txt included.
func TestByteLimit(t *testing.T) {
	const max = 4096
	x := newRec(t, func(c *Config) { c.MaxBytes = max })
	x.open()
	for i := 0; i < 50; i++ {
		x.r.Screen(sample(fmt.Sprintf("screen %d %s", i, strings.Repeat("x", 200))))
	}
	x.r.Close()
	total := int64(0)
	for _, n := range x.names() {
		fi, err := os.Lstat(filepath.Join(x.dir, n))
		if err != nil {
			t.Fatal(err)
		}
		total += fi.Size()
	}
	if total > max {
		t.Fatalf("%d bytes written, the bound is %d", total, max)
	}
	if lim := x.read(LimitName); !strings.Contains(lim, "would pass 4096 bytes") {
		t.Fatalf("LIMIT.txt %q", lim)
	}
	if _, err := os.Lstat(filepath.Join(x.dir, "0001.txt")); err != nil {
		t.Fatal("no pair was written before the bound")
	}
}

// LIMIT.txt counts toward MaxBytes: small lines that fill the bound up to
// less than one line leave no room for LIMIT.txt beyond it.
func TestByteLimitCountsLimitTxt(t *testing.T) {
	max := int64(len(Readme) + 1000)
	x := newRec(t, func(c *Config) { c.MaxBytes = max })
	x.open()
	for i := 0; i < 100; i++ {
		x.r.OSC7501([]byte("p"))
		time.Sleep(50 * time.Microsecond)
	}
	x.r.Close()
	total := int64(0)
	for _, n := range x.names() {
		fi, err := os.Lstat(filepath.Join(x.dir, n))
		if err != nil {
			t.Fatal(err)
		}
		total += fi.Size()
	}
	if total > max {
		t.Fatalf("%d bytes written with LIMIT.txt, the bound is %d", total, max)
	}
	if lim := x.read(LimitName); !strings.HasPrefix(lim, "recording stopped: ") {
		t.Fatalf("LIMIT.txt %q", lim)
	}
}

// The constants are the task's: 400 pairs, 8 MiB, 4 KiB, 500 ms, 300 ms, 2 s,
// 3 s.
func TestTheBounds(t *testing.T) {
	if MaxPairs != 400 || MaxBytes != 8<<20 || MaxPayload != 4096 || PairInterval != 500*time.Millisecond ||
		Settle != 300*time.Millisecond || TornAfter != 2*time.Second || SampleEvery != 3*time.Second || DirName != "record" {
		t.Fatal("a bound changed")
	}
	r := New(Config{})
	if r.cfg.MaxPairs != MaxPairs || r.cfg.MaxBytes != MaxBytes || r.cfg.PairInterval != PairInterval || r.cfg.QueueLen != QueueLen ||
		r.cfg.Settle != Settle || r.cfg.SampleEvery != SampleEvery {
		t.Fatalf("defaults %+v", r.cfg)
	}
}

// Titles and payloads are agent-controlled: each is cut at MaxPayload bytes
// and stored escaped as a JSON string, with the elapsed milliseconds.
func TestTitlesAndPayloadsAreCutAndEscaped(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	x.clock.add(1500 * time.Millisecond)
	evil := "\x1b]0;x\x07\"quote\" \\ back\nnew\u2028line\x00nul"
	x.r.Title(evil)
	x.r.Title(evil)                   // the same title is not recorded twice
	long := strings.Repeat("é", 3000) // 6000 bytes
	x.r.Title(long)
	x.clock.add(250 * time.Millisecond)
	x.r.OSC7501([]byte(evil))
	big := bytes.Repeat([]byte{'a'}, 5000)
	x.r.OSC7501(big)
	x.r.OSC7501([]byte{'s', 0xff, 0xfe, 'x'})
	x.r.Close()

	for _, name := range []string{TitlesName, OSCName} {
		raw := x.read(name)
		for i := 0; i < len(raw); i++ {
			if c := raw[i]; (c < 0x20 && c != '\n') || c == 0x7f {
				t.Fatalf("%s holds the raw byte %#x: %q", name, c, raw)
			}
		}
		if strings.Contains(raw, "\u2028") {
			t.Errorf("%s holds a raw line separator", name)
		}
	}
	titles := x.lines(TitlesName)
	if len(titles) != 2 {
		t.Fatalf("%d title lines", len(titles))
	}
	if titles[0]["title"] != evil || titles[0]["ms"] != float64(1500) || titles[0]["cut"] != false || titles[0]["bytes"] != float64(len(evil)) {
		t.Errorf("title line %v", titles[0])
	}
	cut, _ := titles[1]["title"].(string)
	if len(cut) > MaxPayload || !strings.HasPrefix(long, cut) || titles[1]["cut"] != true || titles[1]["bytes"] != float64(len(long)) {
		t.Errorf("long title: %d bytes, cut %v, bytes %v", len(cut), titles[1]["cut"], titles[1]["bytes"])
	}

	osc := x.lines(OSCName)
	if len(osc) != 3 {
		t.Fatalf("%d payload lines", len(osc))
	}
	if osc[0]["payload"] != evil || osc[0]["ms"] != float64(1750) || osc[0]["utf8"] != true {
		t.Errorf("payload line %v", osc[0])
	}
	if p, _ := osc[1]["payload"].(string); len(p) != MaxPayload || osc[1]["cut"] != true || osc[1]["bytes"] != float64(5000) {
		t.Errorf("big payload: %d bytes, %v", len(p), osc[1]["cut"])
	}
	if osc[2]["utf8"] != false || !strings.HasPrefix(osc[2]["payload"].(string), "s") {
		t.Errorf("invalid payload line %v", osc[2])
	}
}

// The queue drops the oldest item when it is full and counts the drops; the
// count goes to LIMIT.txt once, as "dropped N", when the recording ends, not
// at each pass of the writer.
func TestQueueDropsTheOldest(t *testing.T) {
	x := newRec(t, func(c *Config) { c.QueueLen = 2 })
	// Before Open the writer does not run, so the queue fills.
	for i := 1; i <= 5; i++ {
		x.r.OSC7501([]byte(fmt.Sprintf("payload-%d", i)))
	}
	x.open()
	deadline := time.Now().Add(10 * time.Second)
	for strings.Count(x.read(OSCName), "\n") != 2 {
		if time.Now().After(deadline) {
			t.Fatal("the queue was not written")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := os.Lstat(filepath.Join(x.dir, LimitName)); err == nil {
		t.Fatalf("LIMIT.txt was written before the end: %q", x.read(LimitName))
	}
	x.r.Close()
	osc := x.lines(OSCName)
	if len(osc) != 2 || osc[0]["payload"] != "payload-4" || osc[1]["payload"] != "payload-5" {
		t.Fatalf("payload lines %v", osc)
	}
	if lim := x.read(LimitName); lim != "dropped 3\n" {
		t.Fatalf("LIMIT.txt %q", lim)
	}
	if x.r.Stopped() {
		t.Error("drops stopped the recording")
	}
}

// A write that fails stops the recording quietly: one log line with no path,
// nothing more is taken, and Close returns.
func TestWriteFailureStopsQuietly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	x := newRec(t, nil)
	x.open()
	if err := os.Chmod(x.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(x.dir, 0o700) })
	x.r.Screen(sample("cannot be written"))
	deadline := time.Now().Add(10 * time.Second)
	for !x.r.Stopped() {
		if time.Now().After(deadline) {
			t.Fatal("the failed write did not stop the recording")
		}
		time.Sleep(2 * time.Millisecond)
	}
	x.r.Screen(sample("after"))
	x.r.OSC7501([]byte("after"))
	x.r.Close()
	l := x.log.all()
	if len(l) != 1 || !strings.Contains(l[0], "recording screens stopped") || !strings.Contains(l[0], "permission denied") {
		t.Fatalf("log %q", l)
	}
	if strings.Contains(l[0], x.dir) || strings.Contains(l[0], "/") {
		t.Errorf("the log line names a path: %q", l[0])
	}
	if got := x.read(OSCName); got != "" {
		t.Errorf("written after the failure: %q", got)
	}
}

// Close before Open writes nothing, and a later Open is refused.
func TestCloseBeforeOpenWritesNothing(t *testing.T) {
	x := newRec(t, nil)
	x.r.OSC7501([]byte("early"))
	x.r.Close()
	x.r.Close()
	if err := x.r.Open(x.dir); err == nil {
		t.Fatal("Open after Close passed")
	}
	if _, err := os.Lstat(x.dir); err == nil {
		t.Fatal("a folder was made")
	}
}

// fakePane is a Pane whose position, size, title, screen and parser state a
// test sets. Its zero parser state is settled: at ground, no frame open.
type fakePane struct {
	pos        uint64
	cols, rows int
	title      string
	text       string
	snaps      int
	// midSequence: the parser is not at ground; frame: mode 2026 is set.
	midSequence, frame bool
}

func (p *fakePane) Size() (int, int) { return p.cols, p.rows }
func (p *fakePane) Title() string    { return p.title }
func (p *fakePane) Quiescent() bool  { return !p.midSequence }
func (p *fakePane) ModeSet() sessionpane.ModeSet {
	if p.frame {
		return sessionpane.ModeSet{DEC: []int{25, 2026}}
	}
	return sessionpane.ModeSet{DEC: []int{25}}
}
func (p *fakePane) TextSnapshot() sessionpane.TextSnapshot {
	p.snaps++
	return sessionpane.TextSnapshot{Text: p.text, Cols: p.cols, Rows: p.rows, Title: p.title}
}

func (p *fakePane) screen(fn func(Pane, uint64)) { fn(p, p.pos) }

// A look snapshots the pane only after output or a resize, once the screen
// has been unchanged for Settle, at most once per PairInterval, and records a
// title when it changed.
func TestLookSnapshotsOnlyChangesAndAtMostOncePerInterval(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	p := &fakePane{cols: 40, rows: 5, title: "t1", text: "one"}
	var w watcher
	look := func() { w.look(x.r, p.screen, false) }
	want := func(n int, what string) {
		t.Helper()
		if p.snaps != n {
			t.Fatalf("%d snapshots %s, want %d", p.snaps, what, n)
		}
	}

	look()
	want(0, "at the first look: the screen has not settled")
	x.clock.add(300 * time.Millisecond)
	look()
	want(1, "once the first screen settled")
	x.clock.add(time.Second)
	look()
	want(1, "with nothing new")
	p.pos, p.text = 10, "two"
	look()
	want(1, "at the look that saw output")
	x.clock.add(300 * time.Millisecond)
	look()
	want(2, "once the output settled")
	p.pos, p.text, p.title = 20, "three", "t2"
	x.clock.add(100 * time.Millisecond)
	look()
	x.clock.add(300 * time.Millisecond)
	look()
	want(2, "settled, within the interval")
	x.clock.add(100 * time.Millisecond)
	look()
	want(3, "settled, after the interval")
	x.clock.add(time.Second)
	p.cols = 50
	look()
	x.clock.add(300 * time.Millisecond)
	look()
	want(4, "after a resize")
	x.clock.add(time.Second)
	p.pos = 30 // output that changed nothing visible: a snapshot, no pair
	look()
	x.clock.add(300 * time.Millisecond)
	look()
	want(5, "after output that changed nothing")
	x.r.Close()
	wantPairs := []string{"0001.json", "0001.txt", "0002.json", "0002.txt", "0003.json", "0003.txt", "0004.json", "0004.txt"}
	var pairs []string
	for _, n := range x.names() {
		if strings.HasPrefix(n, "000") {
			pairs = append(pairs, n)
		}
	}
	if !reflect.DeepEqual(pairs, wantPairs) {
		t.Fatalf("pairs %v, want %v", pairs, wantPairs)
	}
	titles := x.lines(TitlesName)
	if len(titles) != 2 || titles[0]["title"] != "t1" || titles[1]["title"] != "t2" {
		t.Fatalf("titles %v", titles)
	}
}

// A screen that keeps changing (an animated spinner) is not snapshotted by the
// settle rule while it changes, so it cannot fill the pairs: it is sampled
// once every SampleEvery instead. It is taken by the settle rule once it has
// been unchanged for Settle, and the last look takes it at once.
func TestLookWaitsForAnAnimationToSettle(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	p := &fakePane{cols: 40, rows: 5, title: "t", text: "spin"}
	var w watcher
	for i := 0; i < 100; i++ {
		p.pos++
		p.text = fmt.Sprintf("working %c", "|/-\\"[i%4])
		w.look(x.r, p.screen, false)
		x.clock.add(100 * time.Millisecond)
	}
	// Ten seconds of changes: a sample at 3, 6 and 9 seconds, and no other.
	if p.snaps != 3 {
		t.Fatalf("%d snapshots of a screen that never settled, want 3 samples", p.snaps)
	}
	x.clock.add(200 * time.Millisecond)
	w.look(x.r, p.screen, false)
	if p.snaps != 4 {
		t.Fatalf("%d snapshots once it settled", p.snaps)
	}
	x.clock.add(time.Second)
	p.pos, p.text = p.pos+1, "the end"
	w.look(x.r, p.screen, true)
	if p.snaps != 5 {
		t.Fatalf("%d snapshots after the last look", p.snaps)
	}
	x.r.Close()
	if x.read("0004.txt") != "working \\\n" || x.read("0005.txt") != "the end\n" {
		t.Fatalf("pairs %q %q", x.read("0004.txt"), x.read("0005.txt"))
	}
	for name, sampled := range map[string]bool{"0001": true, "0002": true, "0003": true, "0004": false, "0005": false} {
		if got := pairFlag(t, x, name, "sampled"); got != sampled {
			t.Errorf("%s.json sampled %v, want %v", name, got, sampled)
		}
	}
}

// pairFlag reads the flag key of the pair name's .json: true when it is there
// and true, false when it is absent; any other value fails the test.
func pairFlag(t *testing.T, x *rec, name, key string) bool {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(x.read(name+".json")), &m); err != nil {
		t.Fatal(err)
	}
	v, has := m[key]
	if has && v != true {
		t.Fatalf("%s.json %s is %v: the field is true or absent", name, key, v)
	}
	return has
}

// spin is a fake pane that shows a working screen: each step is new output
// that changes the text (an elapsed-time counter), at the given pace.
type spin struct {
	t     *testing.T
	x     *rec
	p     *fakePane
	w     watcher
	start time.Time
	n     int
	at    []time.Duration // when each snapshot was taken, from start
}

func newSpin(t *testing.T, x *rec) *spin {
	return &spin{t: t, x: x, p: &fakePane{cols: 40, rows: 5, title: "✶ working"}, start: x.clock.now()}
}

// run makes output and looks at the pane every step for d.
func (s *spin) run(d, step time.Duration) {
	for end := s.x.clock.now().Add(d); s.x.clock.now().Before(end); s.x.clock.add(step) {
		s.n++
		s.p.pos++
		s.p.text = fmt.Sprintf("✶ Working… (%d)", s.n)
		s.look()
	}
}

// look looks at the pane once, and notes the time of a snapshot it took.
func (s *spin) look() {
	before := s.p.snaps
	s.w.look(s.x.r, s.p.screen, false)
	if s.p.snaps != before {
		s.at = append(s.at, s.x.clock.now().Sub(s.start))
	}
}

// A screen that keeps changing and never settles (Claude Code's working
// screen, with its spinner and elapsed time) is sampled once every
// SampleEvery, and never faster, however often the pane is looked at and
// output comes; each sample is a pair marked "sampled": true.
func TestANeverSettlingScreenIsSampledEverySampleEvery(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	s := newSpin(t, x)
	s.run(10*time.Second, 20*time.Millisecond)
	want := []time.Duration{SampleEvery, 2 * SampleEvery, 3 * SampleEvery}
	if !reflect.DeepEqual(s.at, want) {
		t.Fatalf("snapshots at %v, want one each %v: %v", s.at, SampleEvery, want)
	}
	x.r.Close()
	for i := range want {
		name := fmt.Sprintf("%04d", i+1)
		if !pairFlag(t, x, name, "sampled") || pairFlag(t, x, name, "torn") {
			t.Errorf("%s.json: %s", name, x.read(name+".json"))
		}
	}
	if _, err := os.Lstat(filepath.Join(x.dir, "0004.txt")); err == nil {
		t.Fatal("a fourth pair was written")
	}
}

// A screen that settles is taken by the settle rule: its one pair, with no
// "sampled", and nothing more while it stands still. A sample is not taken
// before the screen has changed for SampleEvery. A screen that settles on the
// text of the sample just taken is not recorded a second time.
func TestASettledScreenIsNotSampled(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	s := newSpin(t, x)
	s.run(SampleEvery-500*time.Millisecond, 100*time.Millisecond)
	if len(s.at) != 0 {
		t.Fatalf("snapshots at %v of a screen that changed for less than %v", s.at, SampleEvery)
	}
	for i := 0; i < 100; i++ { // ten seconds with no output
		x.clock.add(100 * time.Millisecond)
		s.look()
	}
	if len(s.at) != 1 {
		t.Fatalf("snapshots at %v, want the one pair of the settled screen", s.at)
	}

	// Changing again: sampled once it has changed for SampleEvery, and then
	// output that leaves the screen as it is, which settles.
	s.run(SampleEvery+50*time.Millisecond, 100*time.Millisecond)
	if len(s.at) != 2 {
		t.Fatalf("snapshots at %v, want a sample", s.at)
	}
	s.p.pos++
	s.look()
	for i := 0; i < 10; i++ {
		x.clock.add(100 * time.Millisecond)
		s.look()
	}
	if len(s.at) != 3 {
		t.Fatalf("snapshots at %v, want the settled one too", s.at)
	}
	x.r.Close()
	if pairFlag(t, x, "0001", "sampled") || !pairFlag(t, x, "0002", "sampled") {
		t.Errorf("0001.json %s\n0002.json %s", x.read("0001.json"), x.read("0002.json"))
	}
	if _, err := os.Lstat(filepath.Join(x.dir, "0003.txt")); err == nil {
		t.Fatalf("the screen of the sample was recorded twice: %q", x.read("0003.txt"))
	}
}

// A sample waits for a whole frame as a settled snapshot does: while a mode
// 2026 frame is open it is not taken, it is taken when the frame closes, and
// one that waited TornAfter is taken anyway, marked torn and sampled. The next
// sample is due SampleEvery after the last one was taken.
func TestASampleWaitsForAWholeFrame(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	s := newSpin(t, x)
	s.run(SampleEvery-100*time.Millisecond, 100*time.Millisecond)
	s.p.frame = true
	s.run(600*time.Millisecond, 100*time.Millisecond)
	if len(s.at) != 0 {
		t.Fatalf("snapshots at %v while a frame was open", s.at)
	}
	s.p.frame = false
	s.run(100*time.Millisecond, 100*time.Millisecond)
	if want := SampleEvery + 500*time.Millisecond; len(s.at) != 1 || s.at[0] != want {
		t.Fatalf("snapshots at %v, want one at %v, when the frame closed", s.at, want)
	}
	s.run(SampleEvery-100*time.Millisecond, 100*time.Millisecond)
	s.p.frame = true
	s.run(TornAfter+500*time.Millisecond, 100*time.Millisecond)
	if want := 2*SampleEvery + 500*time.Millisecond + TornAfter; len(s.at) != 2 || s.at[1] != want {
		t.Fatalf("snapshots at %v, want the second at %v, once it waited %v", s.at, want, TornAfter)
	}
	x.r.Close()
	if !pairFlag(t, x, "0001", "sampled") || pairFlag(t, x, "0001", "torn") {
		t.Errorf("0001.json %s", x.read("0001.json"))
	}
	if !pairFlag(t, x, "0002", "sampled") || !pairFlag(t, x, "0002", "torn") {
		t.Errorf("0002.json %s", x.read("0002.json"))
	}
}

// Samples count toward MaxPairs like any pair: they stop at the cap, with
// the line of LIMIT.txt, and the titles go on.
func TestSamplesStopAtThePairCap(t *testing.T) {
	x := newRec(t, func(c *Config) { c.MaxPairs = 2 })
	x.open()
	s := newSpin(t, x)
	s.run(20*time.Second, 100*time.Millisecond)
	if len(s.at) < 2 {
		t.Fatalf("snapshots at %v", s.at)
	}
	s.p.pos, s.p.title = s.p.pos+1, "after the cap"
	s.look()
	x.r.Close()
	want := []string{"0001.json", "0001.txt", "0002.json", "0002.txt", LimitName, ReadmeName, OSCName, TitlesName}
	if got := x.names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	for _, name := range []string{"0001", "0002"} {
		if !pairFlag(t, x, name, "sampled") {
			t.Errorf("%s.json %s", name, x.read(name+".json"))
		}
	}
	if lim := x.read(LimitName); !strings.HasPrefix(lim, "screens stopped: 2 screens") {
		t.Fatalf("LIMIT.txt %q", lim)
	}
	if titles := x.lines(TitlesName); len(titles) != 2 || titles[1]["title"] != "after the cap" {
		t.Errorf("titles %v", titles)
	}
}

// Watch stops at done and closes the recorder.
func TestWatchStopsAtDoneAndCloses(t *testing.T) {
	x := newRec(t, func(c *Config) { c.PollInterval = time.Millisecond; c.Now = time.Now })
	x.open()
	var mu sync.Mutex
	p := &fakePane{cols: 40, rows: 5, title: "t", text: "screen"}
	screenFn := func(fn func(Pane, uint64)) {
		mu.Lock()
		defer mu.Unlock()
		p.screen(fn)
	}
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() { x.r.Watch(screenFn, done); close(ended) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := p.snaps
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no snapshot")
		}
		time.Sleep(time.Millisecond)
	}
	close(done)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not end")
	}
	if x.read("0001.txt") != "screen\n" {
		t.Fatalf("0001.txt %q", x.read("0001.txt"))
	}
	x.r.OSC7501([]byte("after"))
	if got := x.read(OSCName); got != "" {
		t.Errorf("taken after Watch ended: %q", got)
	}
}

// When the session ends, Watch takes one last look with no interval to wait
// for: the screen shown at the end is recorded even when the last pair was
// taken just before, and what was queued is written before Watch returns. The
// test does not call Close itself.
func TestWatchRecordsTheLastScreenWhenTheSessionEnds(t *testing.T) {
	x := newRec(t, func(c *Config) {
		c.PollInterval, c.PairInterval, c.Now = time.Millisecond, time.Hour, time.Now
	})
	x.open()
	var mu sync.Mutex
	p := &fakePane{cols: 40, rows: 5, title: "t", text: "first"}
	screenFn := func(fn func(Pane, uint64)) {
		mu.Lock()
		defer mu.Unlock()
		p.screen(fn)
	}
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() { x.r.Watch(screenFn, done); close(ended) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(x.dir, "0001.txt")); err == nil && string(b) == "first\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no first pair")
		}
		time.Sleep(time.Millisecond)
	}
	// The last screen comes within the pair interval of the first: only the
	// look at the end can take it.
	mu.Lock()
	p.pos, p.text, p.title = 10, "last", "last title"
	mu.Unlock()
	x.r.OSC7501([]byte("state=last"))
	close(done)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not end")
	}
	if got := x.read("0002.txt"); got != "last\n" {
		t.Fatalf("0002.txt %q, want the last screen", got)
	}
	if !strings.Contains(x.read("0002.json"), `"title": "last title"`) {
		t.Errorf("0002.json %s", x.read("0002.json"))
	}
	if osc := x.lines(OSCName); len(osc) != 1 || osc[0]["payload"] != "state=last" {
		t.Errorf("payload lines %v", osc)
	}
}

// A due snapshot waits, the screen kept marked as changed, while the parser is
// in the middle of a sequence or a synchronized-output frame (mode 2026) is
// open, as the fence does; it is taken as soon as both settle. One that has
// waited TornAfter is taken anyway and its pair says "torn": true, and so is
// one the last look takes while they are not settled.
func TestLookWaitsForTheParserAndTheFrame(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	p := &fakePane{cols: 40, rows: 5, title: "t", text: "one"}
	var w watcher
	look := func(final bool) { w.look(x.r, p.screen, final) }
	want := func(n int, what string) {
		t.Helper()
		if p.snaps != n {
			t.Fatalf("%d snapshots %s, want %d", p.snaps, what, n)
		}
	}
	look(false)
	x.clock.add(Settle)
	look(false)
	want(1, "of a settled screen")

	x.clock.add(time.Second)
	p.pos, p.text, p.frame = 10, "two", true
	look(false)
	x.clock.add(Settle)
	look(false)
	x.clock.add(time.Second)
	look(false)
	want(1, "while a frame is open")
	p.frame = false
	x.clock.add(100 * time.Millisecond)
	look(false)
	want(2, "once the frame closed")

	x.clock.add(time.Second)
	p.pos, p.text, p.midSequence = 20, "three", true
	look(false)
	x.clock.add(Settle)
	look(false) // due, and waiting from here
	x.clock.add(TornAfter - 100*time.Millisecond)
	look(false)
	want(2, "while the parser is in a sequence")
	x.clock.add(100 * time.Millisecond)
	look(false)
	want(3, "once it waited TornAfter")

	x.clock.add(time.Second)
	p.pos, p.text, p.midSequence, p.frame = 30, "four", false, true
	look(true)
	want(4, "at the last look")
	x.r.Close()

	for name, torn := range map[string]bool{"0001": false, "0002": false, "0003": true, "0004": true} {
		raw := x.read(name + ".json")
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		if got, has := m["torn"]; torn && got != true || !torn && has {
			t.Errorf("%s.json torn %v (present %v), want %v", name, got, has, torn)
		}
	}
	if x.read("0003.txt") != "three\n" || x.read("0004.txt") != "four\n" {
		t.Errorf("pairs %q %q", x.read("0003.txt"), x.read("0004.txt"))
	}
}

// LIMIT.txt holds at most three lines, each of a bounded length, and the
// longest they can be fits in the bytes the bound keeps for it.
func TestLimitLinesFitTheirReserve(t *testing.T) {
	longest := len(pairsLine(math.MaxInt)) + len(bytesLine(math.MaxInt64)) + len(dropsLine(math.MaxUint64))
	if longest > limitReserve {
		t.Fatalf("the longest LIMIT.txt is %d bytes, the reserve %d", longest, limitReserve)
	}
}

// A payload over MaxPayload is cut at a character boundary, and "utf8" says
// whether the bytes kept are valid: a valid payload cut where a character
// would be split stays valid, one that is not valid stays marked, and a run
// of bytes with no character start is cut at MaxPayload.
func TestAPayloadIsCutAtACharacterBoundary(t *testing.T) {
	x := newRec(t, nil)
	x.open()
	valid := "a" + strings.Repeat("é", 2500) // MaxPayload falls inside an é
	x.r.OSC7501([]byte(valid))
	x.r.OSC7501(bytes.Repeat([]byte{0x80}, 5000))
	x.r.Close()
	osc := x.lines(OSCName)
	if len(osc) != 2 {
		t.Fatalf("%d payload lines", len(osc))
	}
	p, _ := osc[0]["payload"].(string)
	if osc[0]["utf8"] != true || osc[0]["cut"] != true || osc[0]["bytes"] != float64(len(valid)) ||
		len(p) != MaxPayload-1 || !strings.HasPrefix(valid, p) {
		t.Errorf("valid payload: %d bytes kept, %v", len(p), osc[0])
	}
	if osc[1]["utf8"] != false || osc[1]["cut"] != true || osc[1]["bytes"] != float64(5000) {
		t.Errorf("invalid payload: %v", osc[1])
	}
}

// A pair the queue dropped does not count as recorded: the same screen is
// queued again when it comes back.
func TestADroppedPairIsTakenAgain(t *testing.T) {
	x := newRec(t, func(c *Config) { c.QueueLen = 2 })
	a := sample("the screen that was dropped")
	x.r.Screen(a)
	x.r.OSC7501([]byte("one"))
	x.r.OSC7501([]byte("two")) // the queue is full: the pair is dropped
	x.r.Screen(a)
	x.open()
	x.r.Close()
	if got := x.read("0001.txt"); got != a.Text+"\n" {
		t.Fatalf("0001.txt %q", got)
	}
	if lim := x.read(LimitName); lim != "dropped 2\n" {
		t.Errorf("LIMIT.txt %q", lim)
	}
}
