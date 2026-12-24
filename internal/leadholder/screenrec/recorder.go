//go:build linux && (ataniq_canary || ataniq_devlaunch)

package screenrec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"ataniq/internal/inject/screen"
)

// The names of the recording.
const (
	// DirName is the name of the folder in the lead's runtime folder that the
	// daemon gives the holder as --record-dir.
	DirName    = "record"
	ReadmeName = "README.txt"
	TitlesName = "titles.jsonl"
	OSCName    = "osc7501.jsonl"
	LimitName  = "LIMIT.txt"
)

// The bounds of a recording.
const (
	// MaxPairs is the most screen pairs one recording keeps. Reaching it
	// stops the pairs only: the titles and the payloads go on.
	MaxPairs = 400
	// MaxBytes is the most bytes one recording writes, README.txt and
	// LIMIT.txt included: the last limitReserve bytes of it are kept for
	// LIMIT.txt.
	MaxBytes = 8 << 20
	// MaxPayload is the most bytes of one title or one OSC 7501 payload that
	// are kept.
	MaxPayload = 4 << 10
	// PairInterval is the least time between two snapshots of the pane, so
	// between two pairs.
	PairInterval = 500 * time.Millisecond
	// Settle is how long the pane must have had no output and no resize
	// before a snapshot is taken, so that a screen that keeps changing (an
	// animated spinner) does not fill the pairs. The last look, when the
	// session is over, does not wait for it.
	Settle = 300 * time.Millisecond
	// SampleEvery is how often a screen that keeps changing without ever
	// settling (the working screen, with its spinner and its elapsed time) is
	// sampled: one snapshot once it has changed for SampleEvery with no pause
	// of Settle, and one more each SampleEvery while it goes on. Its pair is
	// marked "sampled": true.
	SampleEvery = 3 * time.Second
	// TornAfter is how long a due snapshot waits for the parser to reach
	// ground and for a mode 2026 frame to close. Past it the snapshot is
	// taken anyway and its pair is marked "torn": true.
	TornAfter = 2 * time.Second
	// PollInterval is how often Watch looks at the pane's position, size and
	// title.
	PollInterval = 100 * time.Millisecond
	// QueueLen is the most items waiting for the writer; a new one drops the
	// oldest.
	QueueLen = 32
)

// limitReserve is the part of MaxBytes kept for LIMIT.txt, which holds at
// most three lines of bounded length (pairsLine, bytesLine and dropsLine, each
// written at most once).
const limitReserve = 512

// Readme is the text of README.txt.
const Readme = `Screen recording of one start of a lead, written by ataniq-holder, either for a
scratch lead (--record-dir, the lead's "record_screens": true) or as the capture
of a managed lead of the dev launch build (root's capture switch for its project).

raw, scrub before use; do not commit.

These files are what the agent drew and sent: the screens as the terminal
showed them, the titles as the terminal keeps them (control and bidirectional
characters dropped, at most 256 bytes) and the OSC 7501 payloads unchanged.
They may hold a login
URL, a login code, a session id, a home path, a host name or anything else the
agent showed. Scrub them by hand before any of it goes into a fixture, and
delete this folder once the fixtures are made.

NNNN.txt, NNNN.json  one distinct screen each, once it stood still for about
                     300 ms (and the last one), in the fixture format of
                     internal/inject/screen/testdata ("source": "recorded",
                     no description and no "want" yet); "torn": true marks
                     a screen taken mid-frame, not a fixture as it is;
                     "sampled": true marks a screen that never stood still
                     (a working screen), taken every 3 s while it changed
titles.jsonl         each window title as it changed: "ms", "bytes", "cut",
                     "title"
osc7501.jsonl        each OSC 7501 payload, raw: "ms", "bytes", "cut",
                     "utf8" (the bytes kept are valid UTF-8), "payload"
LIMIT.txt            why the screens or the recording stopped early, and
                     "dropped N", once at the end, when the queue dropped
                     items

"ms" is the milliseconds since the recording began, measured from the
recorder's creation, as the holder started the lead (before the sandbox
started). "bytes" is the length as seen. A payload over 4096 bytes is cut at a
character boundary ("cut": true); every text is stored as a JSON string.
`

// LogKind is what a line of the recorder's log says.
type LogKind int

const (
	// LogStopped: the recording stopped early, at a bound or a failed write,
	// or the count of dropped items could not be written at the end.
	LogStopped LogKind = iota
	// LogScreensEnded: MaxPairs screens were written, so no more are; the
	// titles and the payloads go on.
	LogScreensEnded
)

// Config holds the settings of a Recorder. The zero value is the real thing.
type Config struct {
	// Now is the clock of "ms" and of the snapshot interval; nil is time.Now.
	Now func() time.Time
	// Logf takes the line the recorder logs when it stops early, and the one
	// it logs when the screens end while the titles and payloads go on; nil
	// discards them. A line names no path.
	Logf func(format string, args ...any)
	// OnLog, when set, is given the kind of each line just before Logf is
	// given the line, and no text, for a caller that logs only a word.
	OnLog func(LogKind)

	// MaxPairs, MaxBytes, QueueLen, PairInterval, PollInterval, Settle and
	// SampleEvery replace the constants of the same names when above zero.
	// They are for tests.
	MaxPairs     int
	MaxBytes     int64
	QueueLen     int
	PairInterval time.Duration
	PollInterval time.Duration
	Settle       time.Duration
	SampleEvery  time.Duration
}

// kind is the kind of a queued item.
type kind int

const (
	kindPair kind = iota
	kindTitle
	kindOSC
)

// item is one queued record.
type item struct {
	kind    kind
	ms      int64
	snap    screen.Snapshot
	torn    bool   // the pair's snapshot was taken mid-sequence or in a frame
	sampled bool   // the pair's snapshot was a sample of a screen not settled
	seq     uint64 // the pair's number among the pairs queued
	// text is the title, data the payload, both already cut; size is their
	// length as seen.
	text string
	data []byte
	size int
}

// Recorder records the screens, titles and OSC 7501 payloads of one session.
// Its methods are safe for concurrent use.
type Recorder struct {
	cfg   Config
	begun time.Time

	mu        sync.Mutex
	queue     []item
	drops     uint64
	opened    bool             // Open succeeded: the writer runs
	closing   bool             // Close was called
	stopped   bool             // the recording stopped early, or Open failed
	pairsDone bool             // MaxPairs pairs were written: no more pairs are taken
	last      *screen.Snapshot // the last pair queued and not dropped
	lastSeq   uint64           // its seq
	pairSeq   uint64           // the seq of the last pair queued
	lastTitle string
	wake      chan struct{}
	done      chan struct{} // closed when the writer returns

	// The writer's own state, touched by Open before the writer starts and
	// by the writer after.
	dir, titles, osc, limit int
	pairs                   int
	written                 int64
	reported                uint64
	pairsEnded              bool // the writer said that the pairs stopped
}

// New returns a recorder that queues and writes nothing until Open. Its "ms",
// the milliseconds since the recording began, counts from now: the recording
// begins at the recorder's creation.
func New(cfg Config) *Recorder {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.MaxPairs <= 0 {
		cfg.MaxPairs = MaxPairs
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = MaxBytes
	}
	if cfg.QueueLen <= 0 {
		cfg.QueueLen = QueueLen
	}
	if cfg.PairInterval <= 0 {
		cfg.PairInterval = PairInterval
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = PollInterval
	}
	if cfg.Settle <= 0 {
		cfg.Settle = Settle
	}
	if cfg.SampleEvery <= 0 {
		cfg.SampleEvery = SampleEvery
	}
	return &Recorder{
		cfg: cfg, begun: cfg.Now(),
		wake: make(chan struct{}, 1), done: make(chan struct{}),
		dir: -1, titles: -1, osc: -1, limit: -1,
	}
}

// Error is a failure of the recorder: the step and the system's errno, and
// never a path.
type Error struct {
	Step string
	Err  error
}

func (e *Error) Error() string { return e.Step + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// sysErr keeps only the errno of err, so that no path reaches a log line.
func sysErr(step string, err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return &Error{Step: step, Err: errno}
	}
	return &Error{Step: step, Err: errors.New("failed")}
}

// limitError is a bound that was reached: why, for the log, and its line of
// LIMIT.txt.
type limitError struct{ reason, line string }

func (e *limitError) Error() string { return e.reason }

// elapsed is "ms": the milliseconds since the recording began, at New.
func (r *Recorder) elapsed() int64 {
	ms := r.cfg.Now().Sub(r.begun).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

// pushLocked queues it, with r.mu held, dropping the oldest item when the
// queue is full, and wakes the writer. A dropped pair that is the last one
// queued is forgotten as the last screen, so that the same screen is queued
// again when it is seen again.
func (r *Recorder) pushLocked(it item) {
	if len(r.queue) >= r.cfg.QueueLen {
		if old := r.queue[0]; old.kind == kindPair && old.seq == r.lastSeq {
			r.last = nil
		}
		n := copy(r.queue, r.queue[1:])
		r.queue[n] = item{}
		r.queue = r.queue[:n]
		r.drops++
	}
	r.queue = append(r.queue, it)
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// accepting says new items are taken, with r.mu held.
func (r *Recorder) accepting() bool { return !r.closing && !r.stopped }

// takesPairs says a new pair would be taken: the recorder takes items and
// MaxPairs was not reached.
func (r *Recorder) takesPairs() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accepting() && !r.pairsDone
}

// Screen queues a pair for s when it differs from the last screen queued and
// MaxPairs was not reached.
func (r *Recorder) Screen(s screen.Snapshot) { r.screen(s, false, false) }

// screen is Screen for a snapshot that may be torn (taken while the parser was
// in the middle of a sequence or a mode 2026 frame was open) or sampled (taken
// from a screen that had not settled). Its pair says so. A sample is a pair
// like any other: it counts toward MaxPairs, and one that is the last screen
// queued is not queued again.
func (r *Recorder) screen(s screen.Snapshot, torn, sampled bool) {
	ms := r.elapsed()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.accepting() || r.pairsDone || (r.last != nil && sameScreen(*r.last, s)) {
		return
	}
	c := s
	c.Faint = append([]screen.Span(nil), s.Faint...)
	r.pairSeq++
	r.pushLocked(item{kind: kindPair, ms: ms, snap: c, torn: torn, sampled: sampled, seq: r.pairSeq})
	// The pair is in the queue: it is the last screen until it is dropped.
	r.last, r.lastSeq = &c, r.pairSeq
}

func sameScreen(a, b screen.Snapshot) bool {
	if a.Text != b.Text || a.Cols != b.Cols || a.Rows != b.Rows || a.CursorX != b.CursorX ||
		a.CursorY != b.CursorY || a.CursorHidden != b.CursorHidden || a.AltScreen != b.AltScreen ||
		a.Title != b.Title || len(a.Faint) != len(b.Faint) {
		return false
	}
	for i := range a.Faint {
		if a.Faint[i] != b.Faint[i] {
			return false
		}
	}
	return true
}

// Title queues a line for t when it differs from the last title queued (the
// first is compared with the empty title).
func (r *Recorder) Title(t string) {
	ms := r.elapsed()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.accepting() || t == r.lastTitle {
		return
	}
	r.lastTitle = t
	r.pushLocked(item{kind: kindTitle, ms: ms, text: cutText(t), size: len(t)})
}

// OSC7501 queues a line for one payload of the status protocol, the OSC data
// after "7501;". It copies at most MaxPayload bytes, cut at a character
// boundary (cutBytes), and returns at once: the session calls it where it
// applies output.
func (r *Recorder) OSC7501(data []byte) {
	ms := r.elapsed()
	keep := append([]byte(nil), data[:cutBytes(data)]...)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.accepting() {
		return
	}
	r.pushLocked(item{kind: kindOSC, ms: ms, data: keep, size: len(data)})
}

// cutBytes is where b is cut: all of it when it is at most MaxPayload bytes,
// and otherwise at the start of the character that MaxPayload falls in, so
// that a valid payload stays valid once cut. A byte that starts no character
// within utf8.UTFMax-1 bytes before MaxPayload (bytes that are not UTF-8) is
// cut at MaxPayload.
func cutBytes(b []byte) int {
	if len(b) <= MaxPayload {
		return len(b)
	}
	i := MaxPayload
	for j := 0; j < utf8.UTFMax-1 && i > 0 && !utf8.RuneStart(b[i]); j++ {
		i--
	}
	if !utf8.RuneStart(b[i]) {
		return MaxPayload
	}
	return i
}

// cutText cuts s to at most MaxPayload bytes at a character boundary.
func cutText(s string) string {
	if len(s) <= MaxPayload {
		return s
	}
	i := MaxPayload
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

// Open makes the folder dir (its parent must exist; dir must not), mode 0700,
// writes README.txt and the two line files, and starts the writer. dir is an
// absolute clean path; the parent is opened without following a link at its
// last element, and the folder and the files are made by handle, exclusively
// and without following a link. On an error the recorder records nothing more,
// and what Open made is left as it is. Open or OpenAt is called once.
func (r *Recorder) Open(dir string) error {
	return r.begin(func() error { return r.open(dir) })
}

// OpenAt is Open for the folder name in the folder that parent, an open
// descriptor, names: the folder is made and opened relative to that
// descriptor, with the same checks, mode and files as Open, so that a folder
// the caller checked by its descriptor is the one written in, whatever its
// path names by then. name is one entry: not empty, not "." or "..", with no
// slash or NUL. OpenAt neither keeps nor closes parent.
func (r *Recorder) OpenAt(parent int, name string) error {
	return r.begin(func() error {
		if !entryName(name) {
			return &Error{Step: "open", Err: errors.New("the folder is not one entry")}
		}
		return r.openIn(parent, name)
	})
}

// entryName says name is one entry of a folder.
func entryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// begin runs open once, for Open and OpenAt, and starts the writer when it
// succeeds; when it fails the recorder records nothing more.
func (r *Recorder) begin(open func() error) error {
	r.mu.Lock()
	if r.opened || !r.accepting() {
		r.mu.Unlock()
		return &Error{Step: "open", Err: errors.New("the recorder was opened, closed or stopped before")}
	}
	r.mu.Unlock()
	if err := open(); err != nil {
		r.closeFiles()
		r.mu.Lock()
		r.stopped, r.queue = true, nil
		r.mu.Unlock()
		return err
	}
	r.mu.Lock()
	r.opened = true
	r.mu.Unlock()
	go r.run()
	return nil
}

func (r *Recorder) open(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return &Error{Step: "open", Err: errors.New("the folder is not an absolute clean path")}
	}
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	pfd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return sysErr("open the parent folder", err)
	}
	defer unix.Close(pfd)
	return r.openIn(pfd, name)
}

// openIn makes the folder name in the folder pfd and opens it, its files
// included; pfd stays open.
func (r *Recorder) openIn(pfd int, name string) error {
	if err := unix.Mkdirat(pfd, name, 0o700); err != nil {
		return sysErr("make the folder", err)
	}
	dfd, err := unix.Openat(pfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return sysErr("open the folder", err)
	}
	r.dir = dfd
	var st unix.Stat_t
	if err := unix.Fstat(dfd, &st); err != nil {
		return sysErr("look at the folder", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != unix.Geteuid() {
		return &Error{Step: "look at the folder", Err: errors.New("it is not a folder of this user")}
	}
	if err := unix.Fchmod(dfd, 0o700); err != nil {
		return sysErr("set the mode of the folder", err)
	}
	if err := r.writeFile(ReadmeName, []byte(Readme)); err != nil {
		return err
	}
	r.written = int64(len(Readme))
	if r.titles, err = r.create(TitlesName); err != nil {
		return err
	}
	if r.osc, err = r.create(OSCName); err != nil {
		return err
	}
	return nil
}

// create makes the file name in the folder, exclusively, mode 0600, for
// appending.
func (r *Recorder) create(name string) (int, error) {
	fd, err := unix.Openat(r.dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_APPEND, 0o600)
	if err != nil {
		return -1, sysErr("create "+name, err)
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		unix.Close(fd)
		return -1, sysErr("set the mode of "+name, err)
	}
	return fd, nil
}

// writeFile makes the file name with data.
func (r *Recorder) writeFile(name string, data []byte) error {
	fd, err := r.create(name)
	if err != nil {
		return err
	}
	err = writeAll(fd, data)
	if cerr := unix.Close(fd); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return sysErr("write "+name, err)
	}
	return nil
}

// writeAll writes all of b to fd.
func writeAll(fd int, b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func (r *Recorder) closeFiles() {
	for _, fd := range []*int{&r.titles, &r.osc, &r.limit, &r.dir} {
		if *fd >= 0 {
			unix.Close(*fd)
			*fd = -1
		}
	}
}

// run is the writer: it writes what is queued, in order, until Close and an
// empty queue, or until the recording stops early.
func (r *Recorder) run() {
	defer close(r.done)
	defer r.closeFiles()
	for {
		r.mu.Lock()
		items, drops, closing := r.queue, r.drops, r.closing
		r.queue = nil
		r.mu.Unlock()
		for _, it := range items {
			if err := r.write(it); err != nil {
				r.halt(err)
				return
			}
		}
		if len(items) == 0 {
			if closing {
				r.closeDrops(drops)
				return
			}
			<-r.wake
		}
	}
}

// logf gives OnLog the kind of the line and Logf the line, with no lock held.
func (r *Recorder) logf(kind LogKind, format string, args ...any) {
	if r.cfg.OnLog != nil {
		r.cfg.OnLog(kind)
	}
	r.cfg.Logf(format, args...)
}

// halt stops the recording for good: a bound is written to LIMIT.txt, and the
// one log line says why.
func (r *Recorder) halt(err error) {
	r.mu.Lock()
	r.stopped, r.queue = true, nil
	drops := r.drops
	r.mu.Unlock()
	var lim *limitError
	if !errors.As(err, &lim) {
		r.logf(LogStopped, "recording screens stopped: %v", err)
		return
	}
	line := lim.line
	if drops > r.reported {
		line += dropsLine(drops)
	}
	if werr := r.appendLimit(line); werr != nil {
		r.logf(LogStopped, "recording screens stopped: %s; and %v", lim.reason, werr)
		return
	}
	r.logf(LogStopped, "recording screens stopped: %s", lim.reason)
}

// closeDrops writes the count of dropped items to LIMIT.txt, once, when the
// recording closes; a failure is logged like a failed write.
func (r *Recorder) closeDrops(drops uint64) {
	if drops <= r.reported {
		return
	}
	if err := r.appendLimit(dropsLine(drops)); err != nil {
		r.logf(LogStopped, "recording screens stopped: %v", err)
		return
	}
	r.reported = drops
}

// The lines of LIMIT.txt.
func pairsLine(pairs int) string {
	return fmt.Sprintf("screens stopped: %d screens were written, the most a recording keeps; titles and payloads go on\n", pairs)
}

func bytesLine(max int64) string {
	return fmt.Sprintf("recording stopped: the next record would pass %d bytes in all\n", max)
}

func dropsLine(drops uint64) string { return "dropped " + strconv.FormatUint(drops, 10) + "\n" }

// appendLimit appends to LIMIT.txt, which it makes the first time. Its bytes
// count toward MaxBytes, in the part kept for it.
func (r *Recorder) appendLimit(s string) error {
	if r.limit < 0 {
		fd, err := r.create(LimitName)
		if err != nil {
			return err
		}
		r.limit = fd
	}
	if err := writeAll(r.limit, []byte(s)); err != nil {
		return sysErr("write "+LimitName, err)
	}
	r.written += int64(len(s))
	return nil
}

// endPairs stops the pairs for good, once: the pair that would pass MaxPairs
// and every later one is not written, one line goes to LIMIT.txt and one to
// the log, and the titles and the payloads go on.
func (r *Recorder) endPairs() error {
	if r.pairsEnded {
		return nil
	}
	r.pairsEnded = true
	r.mu.Lock()
	r.pairsDone = true
	r.mu.Unlock()
	why := fmt.Sprintf("%d screens were written, the most a recording keeps", r.pairs)
	if err := r.appendLimit(pairsLine(r.pairs)); err != nil {
		return err
	}
	r.logf(LogScreensEnded, "recording screens: no more screens (%s); titles and payloads go on", why)
	return nil
}

// fits checks the byte bound for n more bytes of a record, which may use
// MaxBytes but the part kept for LIMIT.txt.
func (r *Recorder) fits(n int) error {
	if r.written+int64(n) > r.cfg.MaxBytes-limitReserve {
		return &limitError{reason: fmt.Sprintf("the next record would pass %d bytes in all", r.cfg.MaxBytes), line: bytesLine(r.cfg.MaxBytes)}
	}
	return nil
}

// write writes one item.
func (r *Recorder) write(it item) error {
	switch it.kind {
	case kindPair:
		if r.pairs >= r.cfg.MaxPairs {
			return r.endPairs()
		}
		txt := []byte(it.snap.Text + "\n")
		js, err := pairJSON(it.snap, it.torn, it.sampled)
		if err != nil {
			return &Error{Step: "encode a screen", Err: err}
		}
		if err := r.fits(len(txt) + len(js)); err != nil {
			return err
		}
		name := fmt.Sprintf("%04d", r.pairs+1)
		if err := r.writeFile(name+".txt", txt); err != nil {
			return err
		}
		if err := r.writeFile(name+".json", js); err != nil {
			return err
		}
		r.pairs++
		r.written += int64(len(txt) + len(js))
		return nil
	case kindTitle:
		return r.appendLine(r.titles, TitlesName, titleLine{MS: it.ms, Bytes: it.size, Cut: len(it.text) < it.size, Title: it.text})
	default:
		return r.appendLine(r.osc, OSCName, oscLine{
			MS: it.ms, Bytes: it.size, Cut: len(it.data) < it.size, UTF8: utf8.Valid(it.data), Payload: string(it.data),
		})
	}
}

// titleLine is one line of titles.jsonl.
type titleLine struct {
	MS    int64  `json:"ms"`
	Bytes int    `json:"bytes"`
	Cut   bool   `json:"cut"`
	Title string `json:"title"`
}

// oscLine is one line of osc7501.jsonl.
type oscLine struct {
	MS      int64  `json:"ms"`
	Bytes   int    `json:"bytes"`
	Cut     bool   `json:"cut"`
	UTF8    bool   `json:"utf8"`
	Payload string `json:"payload"`
}

// appendLine writes v as one JSON line to the file fd.
func (r *Recorder) appendLine(fd int, name string, v any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return &Error{Step: "encode a line of " + name, Err: err}
	}
	if err := r.fits(b.Len()); err != nil {
		return err
	}
	if err := writeAll(fd, b.Bytes()); err != nil {
		return sysErr("write "+name, err)
	}
	r.written += int64(b.Len())
	return nil
}

// pairFile is NNNN.json: the fixture format of internal/inject/screen/testdata
// without "want", "torn": true for a snapshot taken mid-sequence or in a mode
// 2026 frame, and "sampled": true for a sample of a screen that had not
// settled (each absent otherwise; neither is a field of a fixture).
type pairFile struct {
	Source       string     `json:"source"`
	Description  string     `json:"description"`
	Cols         int        `json:"cols"`
	Rows         int        `json:"rows"`
	CursorX      int        `json:"cursor_x"`
	CursorY      int        `json:"cursor_y"`
	CursorHidden bool       `json:"cursor_hidden"`
	AltScreen    bool       `json:"alt_screen"`
	Title        string     `json:"title"`
	Faint        []spanFile `json:"faint"`
	Torn         bool       `json:"torn,omitempty"`
	Sampled      bool       `json:"sampled,omitempty"`
}

type spanFile struct {
	Row  int `json:"row"`
	From int `json:"from"`
	To   int `json:"to"`
}

// SourceRecorded is the "source" of every pair.
const SourceRecorded = "recorded"

func pairJSON(s screen.Snapshot, torn, sampled bool) ([]byte, error) {
	f := pairFile{
		Source: SourceRecorded, Cols: s.Cols, Rows: s.Rows, CursorX: s.CursorX, CursorY: s.CursorY,
		CursorHidden: s.CursorHidden, AltScreen: s.AltScreen, Title: s.Title, Torn: torn, Sampled: sampled,
		Faint: make([]spanFile, 0, len(s.Faint)),
	}
	for _, sp := range s.Faint {
		f.Faint = append(f.Faint, spanFile{Row: sp.Row, From: sp.From, To: sp.To})
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Close stops taking items, lets the writer write what is queued, and waits
// for it. It may be called more than once, and before Open: then nothing is
// written.
func (r *Recorder) Close() {
	r.mu.Lock()
	r.closing = true
	opened := r.opened
	if !opened {
		r.queue = nil
	}
	r.mu.Unlock()
	if !opened {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
	<-r.done
}

// Stopped says the recording stopped early: a bound, a failed write or a
// failed Open.
func (r *Recorder) Stopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}
