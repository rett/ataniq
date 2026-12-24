package controljournal

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"
)

// Options configures a Journal. Now and Rand are required.
type Options struct {
	// Now stamps the `at` of a record for display and [Journal.NewestAt].
	// It does not order records. It is called without the journal's lock held.
	Now func() time.Time
	// Rand draws the journal ID and the run IDs; crypto/rand's reader in the
	// daemon.
	Rand io.Reader
	// MaxLine, when set, bounds every line including its newline. Zero uses
	// the format defaults for ordinary records and v2 window requests.
	MaxLine int
	// MaxSize bounds the file. The append that would pass it is refused with
	// [ErrFull]. Default [DefaultMaxSize].
	MaxSize int64
}

const minMaxLine = 128

// Sixteen targets can each carry a base64 directory ID of up to 689
// bytes and a 256-byte launch ID, plus the request's framing and evidence.
func (o Options) lineLimit(kind Kind) int {
	if o.MaxLine != 0 {
		return o.MaxLine
	}
	if kind == KindRequested {
		return 20 << 10
	}
	return DefaultMaxLine
}

func (o Options) normalized() (Options, error) {
	switch {
	case o.Now == nil:
		return o, invalid("Options.Now is required")
	case o.Rand == nil:
		return o, invalid("Options.Rand is required")
	case o.MaxLine < 0 || (o.MaxLine != 0 && o.MaxLine < minMaxLine) || o.MaxLine > 1<<20:
		return o, invalid("Options.MaxLine is out of range")
	case o.MaxSize < 0:
		return o, invalid("Options.MaxSize is negative")
	}
	if o.MaxSize == 0 {
		o.MaxSize = DefaultMaxSize
	}
	return o, nil
}

// Info describes a journal. It carries no record.
type Info struct {
	// JournalID is the random identity written by Create.
	JournalID string
	// RunID is the ID of this open's run record.
	RunID string
	// RecoveredBytes is the size of the torn tail that Open truncated.
	RecoveredBytes int64
}

// Journal is the control journal. It is safe for concurrent use. [Create] and
// [Open] return it; do not copy it.
type Journal struct {
	mu        sync.Mutex
	s         *store
	opts      Options
	journalID string
	runID     string
	n         uint64 // the number of the last line
	recov     int64
	cmds      *cmdTable
	index     journalIndex
	broken    bool
	closed    bool
	fault     func(op string) error // test seam; nil in production
}

// Create makes a new journal in dir, which must exist, be owned by the caller
// and have no group or other access, and writes its header and its run
// record. It refuses an existing journal file ([ErrExists]).
func Create(dir string, opts Options) (*Journal, error) { return open(dir, opts, true, nil) }

// Open opens an existing journal and replays it, then writes the run record
// of this open. It refuses a missing file (os.ErrNotExist), which it never
// creates, and a file that does not replay ([ErrCorrupt]); it recovers only a
// torn tail, described in the package comment.
func Open(dir string, opts Options) (*Journal, error) { return open(dir, opts, false, nil) }

func randomHex(r io.Reader, n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("controljournal: no randomness: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func open(dir string, opts Options, create bool, fault func(string) error) (_ *Journal, err error) {
	opts, err = opts.normalized()
	if err != nil {
		return nil, err
	}
	s, err := acquire(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	hit := func(op string) error {
		if fault == nil {
			return nil
		}
		return fault(op)
	}
	if create {
		id, e := randomHex(opts.Rand, 16)
		if e != nil {
			return nil, e
		}
		line, e := Encode(Record{N: 1, Kind: KindHeader, At: opts.Now().UTC(), Format: Format, JournalID: id})
		if e != nil {
			return nil, e
		}
		if err = s.create(line, hit); err != nil {
			return nil, err
		}
	} else if err = s.load(); err != nil {
		return nil, err
	}
	if s.size > opts.MaxSize {
		return nil, fmt.Errorf("%w: the file of %d bytes is over the bound of %d", ErrCorrupt, s.size, opts.MaxSize)
	}
	p := &replayer{cmds: newCmdTable()}
	valid, err := replay(s.reader(), opts, p)
	if err != nil {
		return nil, err
	}
	if p.keyAddUsed {
		if err := s.ensureKeyAddMarker(); err != nil {
			return nil, err
		}
	}
	var recovered int64
	if valid != s.size {
		recovered = s.size - valid
		if err = s.truncate(valid); err != nil {
			return nil, err
		}
	}
	j := &Journal{
		s: s, opts: opts, journalID: p.journalID, n: p.n, cmds: p.cmds,
		index: p.index, recov: recovered, fault: fault,
	}
	run, err := randomHex(opts.Rand, 16)
	if err != nil {
		return nil, err
	}
	j.runID = run
	at := opts.Now().UTC()
	j.mu.Lock()
	marker := Record{Kind: KindRun, At: at, RunID: run}
	if p.legacy {
		marker.Format = Format
	}
	err = j.appendLocked(marker)
	j.mu.Unlock()
	if err != nil {
		return nil, err
	}
	j.cmds.run = run
	return j, nil
}

// replayer checks the lines of a journal in order and keeps what the next
// line is checked against.
type replayer struct {
	visit      func(Record) error
	legacy     bool
	journalID  string
	n          uint64
	runs       int
	cmds       *cmdTable
	index      journalIndex
	keyAddUsed bool
}

func (p *replayer) accept(r Record) error {
	if r.N != p.n+1 {
		return fmt.Errorf("n is %d, want %d", r.N, p.n+1)
	}
	switch {
	case p.n == 0 && r.Kind != KindHeader:
		return errors.New("the first line is not the header")
	case p.n != 0 && r.Kind == KindHeader:
		return errors.New("a second header")
	case r.Kind == KindHeader:
		p.journalID = r.JournalID
		p.legacy = r.Format == legacyFormat
	case r.Kind == KindRun:
		if r.Format != "" {
			if !p.legacy {
				return errors.New("unexpected format change")
			}
			p.legacy = false
		}
		p.runs++
		p.cmds.run = r.RunID
	case p.runs == 0:
		return fmt.Errorf("a %s record before the first run record", r.Kind)
	case r.Kind == KindKeyAdd:
		if err := p.index.checkKeyAdd(r, true); err != nil {
			return err
		}
		p.keyAddUsed = true
	case r.Kind == KindAdmitted:
		a := admittedOf(r)
		if err := p.cmds.checkAdmit(a.key()); err != nil {
			return err
		}
		p.cmds.admit(a, r.N)
	case r.Kind == KindOutcome:
		o := Outcome{Issuer: r.Issuer, ClientID: r.ClientID, CommandID: r.CommandID, Result: r.Result, Reason: r.Reason, LaunchID: r.LaunchID}
		if err := p.cmds.checkOutcome(o); err != nil {
			return err
		}
		p.cmds.settle(o)
	}
	p.index.observe(r)
	p.n = r.N
	return nil
}

// Replay reads a complete journal with the default bounds, without opening,
// locking or repairing anything. It calls visit for each validated record.
// Unlike Open it refuses a torn tail. Only a nil return validates the whole
// stream.
func Replay(r io.Reader, visit func(Record) error) error {
	const limit = DefaultMaxSize + 1
	reader := &io.LimitedReader{R: r, N: limit}
	valid, err := replay(reader, Options{}, &replayer{cmds: newCmdTable(), visit: visit})
	if err != nil {
		return err
	}
	if reader.N == 0 {
		return fmt.Errorf("%w: journal exceeds size limit", ErrCorrupt)
	}
	if valid != limit-reader.N {
		return fmt.Errorf("%w: incomplete journal line", ErrCorrupt)
	}
	return nil
}

// replay reads the journal line by line and returns the size of the part that
// replays. A final fragment without its newline is a torn append: it is not
// part of that size, and the caller truncates it. Anything else that does not
// replay is [ErrCorrupt].
func replay(r io.Reader, opts Options, p *replayer) (valid int64, err error) {
	ordinary, requested := opts.lineLimit(""), opts.lineLimit(KindRequested)
	br := bufio.NewReaderSize(r, requested+1)
	for {
		line, err := br.ReadSlice('\n')
		maxLine := ordinary
		// The canonical prefix also identifies a torn v2 request. Other
		// overlong tails remain corruption, even without their newline.
		if len(line) >= ordinary && requested > ordinary && !p.legacy && p.runs > 0 &&
			bytes.HasPrefix(line, fmt.Appendf(nil, `{"n":%d,"kind":"requested",`, p.n+1)) {
			maxLine = requested
		}
		switch {
		case err == nil:
			if len(line) > maxLine {
				return 0, fmt.Errorf("%w: line %d is over the bound of %d bytes", ErrCorrupt, p.n+1, maxLine)
			}
			rec, e := decode(line, p.legacy)
			if e == nil {
				e = p.accept(rec)
			}
			if e != nil {
				return 0, fmt.Errorf("line %d: %w", p.n+1, asCorrupt(e))
			}
			if p.visit != nil {
				if err := p.visit(rec); err != nil {
					return 0, err
				}
			}
			valid += int64(len(line))
		case errors.Is(err, bufio.ErrBufferFull):
			return 0, fmt.Errorf("%w: line %d is over the bound of %d bytes", ErrCorrupt, p.n+1, maxLine)
		case errors.Is(err, io.EOF):
			if len(line) >= maxLine {
				return 0, fmt.Errorf("%w: the last fragment is over the bound of %d bytes", ErrCorrupt, maxLine)
			}
			if p.n == 0 {
				return 0, fmt.Errorf("%w: no complete header", ErrCorrupt)
			}
			return valid, nil
		default:
			return 0, err
		}
	}
}

func asCorrupt(err error) error {
	if errors.Is(err, ErrCorrupt) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrCorrupt, err)
}

// Info reports the journal's identity.
func (j *Journal) Info() Info {
	j.mu.Lock()
	defer j.mu.Unlock()
	return Info{JournalID: j.journalID, RunID: j.runID, RecoveredBytes: j.recov}
}

// Close releases the file's lock. It writes nothing and is idempotent.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	return j.s.close()
}

// Available reports whether the journal is open and has not broken.
func (j *Journal) Available() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.usable() == nil
}

func (j *Journal) usable() error {
	switch {
	case j.closed:
		return ErrClosed
	case j.broken:
		return ErrBroken
	}
	return nil
}

func (j *Journal) hit(op string) error {
	if j.fault == nil {
		return nil
	}
	return j.fault(op)
}

// fail marks the journal broken after an I/O failure whose effect on the file
// is not known, and returns the cause.
func (j *Journal) fail(err error) error {
	j.broken = true
	return fmt.Errorf("%w: %w", ErrBroken, err)
}

// Break makes the journal broken on the caller's word: a record that the
// journal refused (or could not be built) is a record the file does not hold,
// which is as lost as one a failed sync leaves unknown. The journal does not
// break itself on a refusal, because a refused admission writes nothing and
// admits nothing; the caller of Event breaks it when the event it dropped was
// one the desk depends on. Every later append returns [ErrBroken].
func (j *Journal) Break() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.broken = true
}

// appendLocked is the one path of every append: validate, encode, refuse past
// the bounds, check the name, write, sync, and only then return nil. The
// caller holds j.mu and has set the record's kind, time and fields; the
// journal numbers the line. A refusal of the record or of the size writes
// nothing and leaves the journal usable; a failed write, sync or name check
// breaks it. A new break-glass record holds exactly the operation stop,
// because a break-glass window can hold nothing else; any other operation list
// is a refusal of the record. The rule is here and not in Encode, which Decode
// uses to check a line again, so a journal with an older line that names send
// or interrupt still opens.
func (j *Journal) appendLocked(r Record) error {
	if err := j.usable(); err != nil {
		return err
	}
	if r.Kind == KindBreakGlass && (len(r.Ops) != 1 || r.Ops[0] != OpStop) {
		return invalid("break-glass: a new record holds the operation stop only")
	}
	r.N = j.n + 1
	line, err := Encode(r)
	if err != nil {
		return err
	}
	if limit := j.opts.lineLimit(r.Kind); len(line) > limit {
		return invalid("%s: the line of %d bytes is over the bound of %d", r.Kind, len(line), limit)
	}
	if j.s.size+int64(len(line)) > j.opts.MaxSize {
		return fmt.Errorf("%w: the file of %d bytes takes no further %d", ErrFull, j.s.size, len(line))
	}
	if r.Kind == KindKeyAdd {
		if err := j.index.checkKeyAdd(r, false); err != nil {
			return err
		}
		// A marker refusal leaves the journal untouched and safe to retry.
		if err := j.s.ensureKeyAddMarker(); err != nil {
			return err
		}
	}
	if err := j.s.appendLine(line, j.hit); err != nil {
		return j.fail(err)
	}
	j.index.observe(r)
	j.n = r.N
	return nil
}

// Event appends a desk, break-glass, seat-act or key-add event. It numbers the
// line and stamps its time: N and At of r are ignored. Any other kind is
// refused, as is a record outside the format; nothing is written then.
func (j *Journal) Event(r Record) error {
	if !IsEvent(r.Kind) {
		return invalid("%s is not an event kind", r.Kind)
	}
	r.At = j.opts.Now().UTC()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendLocked(r)
}

// Admitted appends the `admitted` record of a control admission and returns
// nil only after the file's sync: the caller runs the effect after that, never
// before. A second record for a known command ID is refused with a
// *[DuplicateError] that carries the earlier command, and nothing is written.
// A broken journal refuses every admission, which is how control stops once a
// record may have been lost.
func (j *Journal) Admitted(a Admitted) error {
	r := a.record()
	r.At = j.opts.Now().UTC()
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.usable(); err != nil {
		return err
	}
	if err := j.cmds.checkAdmit(a.key()); err != nil {
		return err
	}
	if err := j.appendLocked(r); err != nil {
		return err
	}
	j.cmds.admit(a, j.n)
	return nil
}

// Outcome appends the outcome of a command and moves it along the transition
// table: pending to done, not-done or uncertain; uncertain to done or
// not-done. An unknown command is [ErrUnknownCommand] and any other move is
// [ErrBadTransition]; nothing is written then.
func (j *Journal) Outcome(o Outcome) error {
	r := o.record()
	r.At = j.opts.Now().UTC()
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.usable(); err != nil {
		return err
	}
	if err := j.cmds.checkOutcome(o); err != nil {
		return err
	}
	if err := j.appendLocked(r); err != nil {
		return err
	}
	j.cmds.settle(o)
	return nil
}

// Lookup returns the command of a principal and an ID, as it stands in this
// run. The same ID of another principal is another command.
func (j *Journal) Lookup(p Principal, commandID string) (Command, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cmds.lookup(cmdKey{p, commandID})
}

// Uncertain lists, in admission order, every command that is uncertain: the
// ones a restart left without an outcome and the ones with an explicit
// uncertain outcome. The next login shows them, and the caller recovers each
// by ID (a start through the lookup of its launch). The journal replays and
// resends nothing.
func (j *Journal) Uncertain() []Command {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cmds.uncertain()
}

// OpenKeyAdd describes an unfinished key-add card. The display ID and
// both digests come from the raise, even after approval.
type OpenKeyAdd struct {
	CardID           string
	Reason           string
	NewKeyID         string
	CredentialSHA256 string
	KeySHA256        string
}

type indexedKeyAdd struct {
	OpenKeyAdd
	raised uint64 // line number
}

type journalIndex struct {
	newestAt  time.Time
	keyAdds   map[string]indexedKeyAdd
	endedAdds map[string]bool
}

// checkKeyAdd validates a transition before observe updates the index.
// Only replay accepts older journals that closed a raised card with void.
func (i *journalIndex) checkKeyAdd(r Record, replay bool) error {
	card, open := i.keyAdds[r.CardID]
	switch r.Reason {
	case "raised":
		if !open && !i.endedAdds[r.CardID] {
			return nil
		}
	case "approved", "denied", "expired", "withdrawn":
		if open && card.Reason == "raised" {
			return nil
		}
	case "applied", "void":
		if open && card.Reason == "approved" {
			return nil
		}
		if replay && r.Reason == "void" && open && card.Reason == "raised" {
			return nil
		}
	}
	return invalid("key-add: out-of-order %s for %s", r.Reason, r.CardID)
}

// observe sees each complete record once, on replay or after a successful append.
func (i *journalIndex) observe(r Record) {
	if i.newestAt.IsZero() || r.At.After(i.newestAt) {
		i.newestAt = r.At
	}
	if r.Kind != KindKeyAdd {
		return
	}
	switch r.Reason {
	case "raised":
		if i.keyAdds == nil {
			i.keyAdds = make(map[string]indexedKeyAdd)
		}
		i.keyAdds[r.CardID] = indexedKeyAdd{
			OpenKeyAdd: OpenKeyAdd{CardID: r.CardID, Reason: r.Reason, NewKeyID: r.NewKeyID,
				CredentialSHA256: r.CredentialSHA256, KeySHA256: r.KeySHA256},
			raised: r.N,
		}
	case "approved":
		if card, ok := i.keyAdds[r.CardID]; ok {
			card.Reason = r.Reason
			i.keyAdds[r.CardID] = card
		}
	case "applied", "denied", "expired", "withdrawn", "void":
		delete(i.keyAdds, r.CardID)
		if i.endedAdds == nil {
			i.endedAdds = make(map[string]bool)
		}
		i.endedAdds[r.CardID] = true
	}
}

// OpenKeyAdds returns a snapshot of the raised or approved cards in raise
// order. An uncertain key list append leaves approved open for reconciliation.
func (j *Journal) OpenKeyAdds() []OpenKeyAdd {
	j.mu.Lock()
	defer j.mu.Unlock()
	cards := slices.SortedFunc(maps.Values(j.index.keyAdds), func(a, b indexedKeyAdd) int {
		return cmp.Compare(a.raised, b.raised)
	})
	out := make([]OpenKeyAdd, len(cards))
	for n, card := range cards {
		out[n] = card.OpenKeyAdd
	}
	return out
}

// NewestAt returns the greatest at of all replayed and successfully appended
// records, including the header and every run.
func (j *Journal) NewestAt() time.Time {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.index.newestAt
}
