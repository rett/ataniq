package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatgate"
)

// The seat journal (N4, section 2.8): the seat's own append-only record of
// every control card decision it relays and of its own acts on a desk, kept on
// the authority host and independent of the AI host. For a start card the
// digest of a decision's card is the card_sha256 the home signs into the
// launch record, so the owner can compare the two without trusting the
// daemon. The journal only records what the seat showed and sent; nothing here
// starts a lead or a unit.
//
// The file is DIR/seat-journal.v1.jsonl, one canonical JSON record to a line
// (as package record writes it), chained by the SHA-256 of the line before.
// Nothing rewrites or deletes a line: the only change to an earlier byte is
// the cut of a torn tail, a last line that has no newline, which the open
// follows with a torn-tail record. Any other damage refuses the open.

const (
	// journalFormat is the format word of the header.
	journalFormat = "ataniq.seat-journal/1"
	// journalFileName is the journal's file in its folder.
	journalFileName = "seat-journal.v1.jsonl"
	keyAddMarker    = "key-add.used"
	// journalMaxLine caps a line, newline included.
	journalMaxLine = 64 << 10
	// journalMaxFile caps the file.
	journalMaxFile = 64 << 20
	// zeroPrev is the prev of the first record.
	zeroPrev = "0000000000000000000000000000000000000000000000000000000000000000"
)

// The kinds of a record of format v1.
const (
	jkHeader   = "header"
	jkDecision = "decision"
	jkOutcome  = "outcome"
	jkAct      = "act"
	jkTorn     = "torn-tail"
)

// The results of an outcome or an act.
const (
	jrReported = "reported"
	jrRefused  = "refused"
	jrUnknown  = "unknown"
)

// The fixed codes of the journal's states, each with its fixed text. They are
// the codes a refused control decision names.
const (
	codeJournalOff      = "seat-journal-off"
	codeJournalUnusable = "seat-journal-unusable"
	codeJournalFailed   = "seat-journal-failed"
	codeJournalFull     = "seat-journal-full"
)

// journalError is an error of the journal with a fixed code and a fixed
// text: never a path, a byte of the file or a word of a card.
type journalError struct {
	code, text string
}

func (e *journalError) Error() string { return "ataniq-seat: " + e.text + " (" + e.code + ")" }

var (
	errJournalOff    = &journalError{codeJournalOff, "the seat journal is not configured"}
	errJournalFailed = &journalError{codeJournalFailed, "the seat journal could not be written"}
	errJournalFull   = &journalError{codeJournalFull, "the seat journal is full"}
)

// openError is the refusal of an open, with a fixed reason. It never holds a
// path or a byte of the file.
type openError struct{ reason string }

func (e *openError) Error() string { return "ataniq-seat: the seat journal is unusable: " + e.reason }

var (
	errOpenFolder = &openError{"the folder is not a private folder of this user"}
	errOpenFile   = &openError{"the file is not a private regular file of this user"}
	errOpenLocked = &openError{"another writer holds the journal"}
	errOpenIO     = &openError{"the journal could not be read or written"}
)

// damageError says the file is damaged. why is a fixed word and line the
// number of the line (0 for the file).
type damageError struct {
	why  string
	line int
}

func (e *damageError) Error() string { return "ataniq-seat: the seat journal is damaged: " + e.why }

func damaged(why string, line int) *damageError { return &damageError{why, line} }

// The record structs, one for each kind, with every member and no more. The
// JSON names are the members; package record writes them sorted, and the
// reader below reads them back strictly and requires the same bytes.
type (
	jHeader struct {
		At     string `json:"at"`
		Format string `json:"format"`
		Kind   string `json:"kind"`
		Prev   string `json:"prev"`
		Seq    int    `json:"seq"`
	}
	jDecision struct {
		At           string `json:"at"`
		Card         []byte `json:"card"`
		CardID       string `json:"card_id"`
		CardKind     string `json:"card_kind"`
		CardSHA256   string `json:"card_sha256"`
		ChallengeID  string `json:"challenge_id"`
		CredentialID string `json:"credential_id"`
		Decision     string `json:"decision"`
		Gate         string `json:"gate"`
		KeyID        string `json:"key_id"`
		Kind         string `json:"kind"`
		Prev         string `json:"prev"`
		Seq          int    `json:"seq"`
	}
	jOutcome struct {
		At     string `json:"at"`
		Code   string `json:"code,omitempty"`
		Kind   string `json:"kind"`
		Prev   string `json:"prev"`
		Ref    int    `json:"ref"`
		Result string `json:"result"`
		Seq    int    `json:"seq"`
		State  string `json:"state,omitempty"`
	}
	jAct struct {
		Act         string `json:"act"`
		At          string `json:"at"`
		CardID      string `json:"card_id,omitempty"`
		Code        string `json:"code,omitempty"`
		Epoch       int    `json:"epoch,omitempty"`
		Gate        string `json:"gate"`
		Kind        string `json:"kind"`
		Principal   string `json:"principal"`
		RemoveKeyID string `json:"remove_key_id,omitempty"`
		Prev        string `json:"prev"`
		Result      string `json:"result"`
		Seq         int    `json:"seq"`
	}
	jTorn struct {
		At   string `json:"at"`
		Cut  int    `json:"cut"`
		Kind string `json:"kind"`
		Prev string `json:"prev"`
		Seq  int    `json:"seq"`
	}
)

// entry is a record of any kind. chain sets the members every record has but
// the kind; head returns them.
type entry interface {
	chain(seq int, prev, at string)
	head() (kind string, seq int, prev, at string)
}

func (r *jHeader) chain(seq int, prev, at string)      { r.Seq, r.Prev, r.At = seq, prev, at }
func (r *jHeader) head() (string, int, string, string) { return r.Kind, r.Seq, r.Prev, r.At }

func (r *jDecision) chain(seq int, prev, at string) { r.Seq, r.Prev, r.At = seq, prev, at }
func (r *jDecision) head() (string, int, string, string) {
	return r.Kind, r.Seq, r.Prev, r.At
}

func (r *jOutcome) chain(seq int, prev, at string) { r.Seq, r.Prev, r.At = seq, prev, at }
func (r *jOutcome) head() (string, int, string, string) {
	return r.Kind, r.Seq, r.Prev, r.At
}

func (r *jAct) chain(seq int, prev, at string)      { r.Seq, r.Prev, r.At = seq, prev, at }
func (r *jAct) head() (string, int, string, string) { return r.Kind, r.Seq, r.Prev, r.At }

func (r *jTorn) chain(seq int, prev, at string)      { r.Seq, r.Prev, r.At = seq, prev, at }
func (r *jTorn) head() (string, int, string, string) { return r.Kind, r.Seq, r.Prev, r.At }

// refusedCodes are the fixed codes of a refused outcome or act: each says the
// AI host or the link refused for certain, and nothing was done.
var refusedCodes = map[string]bool{
	"challenge-stale": true, "card-changed": true, "card-expired": true, "cannot-decide": true,
	"assertion-refused": true, "key-revoked": true, "kind-refused": true, "busy": true,
	"not-offered": true, "unavailable": true, "too-large": true, "control-stale": true, "no-card": true,
	ownerwire.CodeRemovalTargetUnavailable: true,
	ownerwire.CodeKeyProbation:             true,
	ownerwire.CodeClockBack:                true,
}

// unknownCodes are the fixed codes of an unknown outcome or act: the call
// went out and its answer is not known.
var unknownCodes = map[string]bool{"outcome-unknown": true, "other-error": true, "state-unusable": true}

// stateWord reports whether s is 1 to 64 bytes of lower-case letters, digits
// and dashes, the shape of the state word the AI host reports.
func stateWord(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// principalWord reports whether s is a desk principal as a card has it: 1 to
// 64 bytes of lower-case letters, digits, dashes and colons.
func principalWord(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == ':') {
			return false
		}
	}
	return true
}

func cardKindWord(s string) bool {
	switch s {
	case controlcard.KindWindow, controlcard.KindRenew, controlcard.KindStart, controlcard.KindUnlock, controlcard.KindKeyRemove, controlcard.KindKeyAdd:
		return true
	}
	return false
}

func actWord(s string) bool {
	switch s {
	case "close", "lock", "brake-off", "unlock", controlcard.KindKeyRemove:
		return true
	}
	return false
}

func resultCode(result, code string) bool {
	switch result {
	case jrReported:
		return code == ""
	case jrRefused:
		return refusedCodes[code]
	case jrUnknown:
		return unknownCodes[code]
	}
	return false
}

// decSummary is what journal-check says of a decision.
type decSummary struct {
	seq                                            int
	at, gate, cardID, cardKind, sha, decision, key string
	outcome                                        string
}

// chain is the state a replay and an append share: the last seq and the digest
// of the last line, the decisions still waiting for their outcome, and the
// counts the reader prints.
type chain struct {
	seq     int
	prev    string
	waiting map[int]*decSummary
	// keep says the summaries of the decisions are kept, for journal-check.
	keep bool
	list []*decSummary

	records, approves, denies, acts int
	keyAddUsed                      bool // a decision kind or refusal unreadable by an older seat
	newerMode                       bool // a decided start card with a permission mode unreadable by an older seat
}

func newChain(keep bool) *chain {
	return &chain{prev: zeroPrev, waiting: map[int]*decSummary{}, keep: keep}
}

// uncertain returns the seqs of the decisions that have no outcome, in order.
func (c *chain) uncertain() []int {
	out := make([]int, 0, len(c.waiting))
	for s := range c.waiting {
		out = append(out, s)
	}
	sort.Ints(out)
	return out
}

// check reads one line (without its newline) strictly, requires it to be the
// next record of the chain, and returns it. It changes nothing.
func (c *chain) check(line []byte, lineNo int) (entry, error) {
	var probe struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(line, &probe) != nil {
		return nil, damaged("not-json", lineNo)
	}
	var e entry
	switch probe.Kind {
	case jkHeader:
		e = new(jHeader)
	case jkDecision:
		e = new(jDecision)
	case jkOutcome:
		e = new(jOutcome)
	case jkAct:
		e = new(jAct)
	case jkTorn:
		e = new(jTorn)
	default:
		return nil, damaged("unknown-kind", lineNo)
	}
	if seatgate.DecodeStrict(json.RawMessage(line), e) != nil {
		return nil, damaged("members", lineNo)
	}
	again, err := record.Marshal(e, "record")
	if err != nil || !bytes.Equal(again, line) {
		return nil, damaged("not-canonical", lineNo)
	}
	kind, seq, prev, at := e.head()
	if seq != c.seq+1 {
		return nil, damaged("seq", lineNo)
	}
	if prev != c.prev {
		return nil, damaged("chain", lineNo)
	}
	if _, err := record.ParseTime(at); err != nil {
		return nil, damaged("time", lineNo)
	}
	if (seq == 1) != (kind == jkHeader) {
		return nil, damaged("header", lineNo)
	}
	switch r := e.(type) {
	case *jHeader:
		if r.Format != journalFormat {
			return nil, damaged("format", lineNo)
		}
	case *jDecision:
		if !c.decisionOK(r) {
			return nil, damaged("decision", lineNo)
		}
	case *jOutcome:
		if !c.outcomeOK(r) {
			return nil, damaged("outcome", lineNo)
		}
	case *jAct:
		if !actOK(r) {
			return nil, damaged("act", lineNo)
		}
	case *jTorn:
		if r.Cut < 1 || r.Cut > journalMaxLine {
			return nil, damaged("torn-tail", lineNo)
		}
	}
	return e, nil
}

func (c *chain) decisionOK(r *jDecision) bool {
	if !record.IsLowerHex(r.Gate, 64) || !ownerwire.ValidControlCardID(r.CardID) || !cardKindWord(r.CardKind) ||
		!record.IsLowerHex(r.CardSHA256, 64) || !record.IsLowerHex(r.KeyID, ownerwire.KeyIDLength) ||
		!record.IsLowerHex(r.ChallengeID, ownerwire.ChallengeIDLength) ||
		(r.Decision != record.DecisionApprove && r.Decision != record.DecisionDeny) {
		return false
	}
	cred, err := base64.RawURLEncoding.Strict().DecodeString(r.CredentialID)
	if err != nil || len(cred) < ownerwire.MinCredentialIDBytes || len(cred) > ownerwire.MaxCredentialIDBytes ||
		base64.RawURLEncoding.EncodeToString(cred) != r.CredentialID {
		return false
	}
	if len(r.Card) == 0 || len(r.Card) > controlcard.MaxCardBytes || record.Digest(r.Card) != r.CardSHA256 {
		return false
	}
	card, err := controlcard.Decode(r.Card)
	if err != nil {
		return false
	}
	if canon, err := controlcard.Encode(card); err != nil || !bytes.Equal(canon, r.Card) {
		return false
	}
	return card.ID == r.CardID && card.Kind == r.CardKind && card.Home.Gate == r.Gate
}

func (c *chain) outcomeOK(r *jOutcome) bool {
	if _, ok := c.waiting[r.Ref]; !ok {
		return false
	}
	if r.Result == jrReported {
		return stateWord(r.State) && r.Code == ""
	}
	return r.State == "" && resultCode(r.Result, r.Code)
}

func actOK(r *jAct) bool {
	if !record.IsLowerHex(r.Gate, 64) || !actWord(r.Act) || !resultCode(r.Result, r.Code) {
		return false
	}
	if r.Act == controlcard.KindKeyRemove {
		if r.Principal != "" || !record.IsLowerHex(r.RemoveKeyID, ownerwire.KeyIDLength) {
			return false
		}
	} else if !principalWord(r.Principal) || r.RemoveKeyID != "" {
		return false
	}
	if r.Act == "close" {
		if r.Epoch < 1 || r.Epoch > controlcard.MaxCount {
			return false
		}
	} else if r.Epoch != 0 {
		return false
	}
	if (r.Act == "unlock" || r.Act == controlcard.KindKeyRemove) && r.Result == jrReported {
		return ownerwire.ValidControlCardID(r.CardID)
	}
	return r.CardID == ""
}

func keyAddCode(code string) bool {
	return code == ownerwire.CodeKeyProbation || code == ownerwire.CodeClockBack
}

// The marker and the read-only rollback check must recognize the same
// words, even when a refusal was returned for an unrelated operation.
func usesKeyAdd(e entry) bool {
	switch r := e.(type) {
	case *jDecision:
		return r.CardKind == controlcard.KindKeyAdd
	case *jOutcome:
		return keyAddCode(r.Code)
	case *jAct:
		return keyAddCode(r.Code)
	}
	return false
}

// usesNewerMode reports whether e decides a start card whose permission mode
// has a capital letter, which an older seat reads as damage. Only the rollback
// check asks: the mode has no marker. check has decoded the card, so one that
// does not decode here is not expected, and counts as unreadable.
func usesNewerMode(e entry) bool {
	r, ok := e.(*jDecision)
	if !ok || r.CardKind != controlcard.KindStart {
		return false
	}
	card, err := controlcard.Decode(r.Card)
	return err != nil || card.Start == nil || strings.ContainsFunc(card.Start.Provider.PermissionMode,
		func(c rune) bool { return c >= 'A' && c <= 'Z' })
}

// apply takes a record that check returned and the line it was read from
// (without its newline) into the chain.
func (c *chain) apply(e entry, line []byte) {
	c.seq++
	c.prev = record.Digest(line)
	c.records++
	c.keyAddUsed = c.keyAddUsed || usesKeyAdd(e)
	c.newerMode = c.newerMode || usesNewerMode(e)
	switch r := e.(type) {
	case *jDecision:
		s := &decSummary{seq: r.Seq, at: r.At, gate: r.Gate, cardID: r.CardID, cardKind: r.CardKind, sha: r.CardSHA256,
			decision: r.Decision, key: r.KeyID}
		c.waiting[r.Seq] = s
		if r.Decision == record.DecisionApprove {
			c.approves++
		} else {
			c.denies++
		}
		if c.keep {
			c.list = append(c.list, s)
		}
	case *jOutcome:
		if s := c.waiting[r.Ref]; s != nil {
			s.outcome = r.Result
			if r.Result == jrReported {
				s.outcome += " " + r.State
			} else {
				s.outcome += " " + r.Code
			}
		}
		delete(c.waiting, r.Ref)
	case *jAct:
		c.acts++
	}
}

// replay is what reading a whole file gives.
type replay struct {
	*chain
	// good is the offset after the last complete line, and torn the number of
	// bytes after it: a last line with no newline.
	good int64
	torn int
}

// replayJournal reads the file from r, size bytes of it, with a line cap of
// journalMaxLine, and checks every line. A last line with no newline is a
// torn tail, not damage; anything else is damage and the error says so.
func replayJournal(r io.Reader, size, max int64, keep bool) (*replay, error) {
	if size > max {
		return nil, damaged("file-too-large", 0)
	}
	rd := bufio.NewReaderSize(io.LimitReader(r, size), journalMaxLine)
	res := &replay{chain: newChain(keep)}
	for lineNo := 1; ; lineNo++ {
		line, err := rd.ReadSlice('\n')
		switch {
		case err == nil:
			body := line[:len(line)-1]
			e, cerr := res.check(body, lineNo)
			if cerr != nil {
				return nil, cerr
			}
			res.apply(e, body)
			res.good += int64(len(line))
		case errors.Is(err, io.EOF):
			res.torn = len(line)
			return res, nil
		case errors.Is(err, bufio.ErrBufferFull):
			return nil, damaged("line-too-long", lineNo)
		default:
			return nil, errOpenIO
		}
	}
}

// journalIO is the part of the open file the journal writes through: a seam,
// so that a test can fail a write or a sync and record their order.
type journalIO interface {
	Write(p []byte) (int, error)
	Sync() error
	Truncate(size int64) error
	Close() error
}

// journalOptions are the seams of an open; the zero value is the command's.
type journalOptions struct {
	now func() time.Time
	// max is the file cap, journalMaxFile when 0.
	max int64
	// wrap, when not nil, wraps the file the journal writes through.
	wrap func(journalIO) journalIO
}

// seatJournal is the open journal. A nil one is the journal that was not
// configured; one made by unusableJournal is the journal whose open was
// refused. Both refuse every control decision.
type seatJournal struct {
	mu         sync.Mutex
	dir        *os.File
	syncMarker func(*os.File) error // file and folder syncs, replaceable in tests
	file       *os.File
	w          journalIO
	st         *chain
	size       int64
	max        int64
	now        func() time.Time
	// code is empty while the journal is usable.
	code string
	// uncertain are the seqs of the decisions without an outcome at open.
	uncertain []int
}

// unusableJournal is the journal of a refused open.
func unusableJournal() *seatJournal { return &seatJournal{code: codeJournalUnusable} }

// status returns the code that refuses control decisions, or "" when the
// journal is usable.
func (j *seatJournal) status() string {
	if j == nil {
		return codeJournalOff
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.code
}

// uncertainSeqs returns the seqs of the decisions that had no outcome when
// the journal was opened.
func (j *seatJournal) uncertainSeqs() []int {
	if j == nil {
		return nil
	}
	return j.uncertain
}

// Close releases the file and with it the lock.
func (j *seatJournal) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return nil
	}
	if j.code == "" {
		j.code = codeJournalUnusable
	}
	f := j.file
	j.file = nil
	return errors.Join(f.Close(), j.dir.Close())
}

// ensureKeyMarker uses the same private folder as the locked journal. Even
// an existing marker needs both syncs in case a previous attempt failed.
func (j *seatJournal) ensureKeyMarker() error {
	f, err := openJournalFile(j.dir, keyAddMarker, syscall.O_WRONLY|syscall.O_CREAT, 0o600, false)
	if err != nil {
		return errJournalFailed
	}
	fi, err := f.Stat()
	if err != nil || fi.Size() != 0 || j.syncMarker(f) != nil {
		f.Close()
		return errJournalFailed
	}
	if f.Close() != nil || j.syncMarker(j.dir) != nil {
		return errJournalFailed
	}
	return nil
}

// markRemovalRequest precedes the act, whose refusal code is known only
// after the relay. Decisions have their own pre-relay write in append.
func (j *seatJournal) markRemovalRequest() error {
	if j == nil {
		return errJournalOff
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.code != "" {
		return j.errFor(j.code)
	}
	return j.ensureKeyMarker()
}

// append writes one record and syncs it before it returns its seq. The chain
// moves only after the sync. A failed write or sync, a record that does not
// pass the reader's own check, or a cap that would be passed, makes the
// journal unusable for the rest of the process, and nothing later is tried.
func (j *seatJournal) append(e entry) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.code != "" {
		return 0, j.errFor(j.code)
	}
	seq := j.st.seq + 1
	e.chain(seq, j.st.prev, record.FormatTime(j.now()))
	body, err := record.Marshal(e, "record")
	var parsed entry
	if err == nil && len(body)+1 <= journalMaxLine {
		parsed, err = j.st.check(body, 0)
	} else if err == nil {
		err = damaged("line-too-long", 0)
	}
	if err != nil {
		j.code = codeJournalFailed
		return 0, errJournalFailed
	}
	line := append(body[:len(body):len(body)], '\n')
	if j.size+int64(len(line)) > j.max {
		j.code = codeJournalFull
		return 0, errJournalFull
	}
	d, decision := parsed.(*jDecision)
	if usesKeyAdd(parsed) || (decision && d.CardKind == controlcard.KindKeyRemove) {
		if err := j.ensureKeyMarker(); err != nil {
			return 0, err
		}
	}
	if n, err := j.w.Write(line); err != nil || n != len(line) {
		j.code = codeJournalFailed
		return 0, errJournalFailed
	}
	if err := j.w.Sync(); err != nil {
		j.code = codeJournalFailed
		return 0, errJournalFailed
	}
	j.st.apply(parsed, body)
	j.size += int64(len(line))
	return seq, nil
}

func (j *seatJournal) errFor(code string) error {
	switch code {
	case codeJournalFull:
		return errJournalFull
	case codeJournalFailed:
		return errJournalFailed
	case codeJournalOff:
		return errJournalOff
	}
	return &journalError{codeJournalUnusable, "the seat journal is unusable"}
}

// openSeatJournal opens the journal in dir, an absolute folder: it makes the
// folder (mode 0700, its parent must exist) and the file (mode 0600) when
// they are missing, refuses a link, a wrong owner or a wide mode, takes the
// file's exclusive lock for the process's life, replays the file, cuts a torn
// tail and appends the header of a new file and the torn-tail record of a cut.
// A refusal changes nothing in a file that was there, except the cut of a
// torn tail that every other check followed.
func openSeatJournal(dir string, o journalOptions) (*seatJournal, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errOpenFolder
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.max == 0 {
		o.max = journalMaxFile
	}
	df, err := openJournalFolder(dir)
	if err != nil {
		return nil, err
	}
	wf, err := openJournalFile(df, journalFileName, syscall.O_WRONLY|syscall.O_APPEND|syscall.O_CREAT, 0o600, true)
	if err != nil {
		df.Close()
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			wf.Close()
			df.Close()
		}
	}()
	rf, err := openJournalFile(df, journalFileName, syscall.O_RDONLY, 0, false)
	if err != nil {
		return nil, err
	}
	defer rf.Close()
	wi, werr := wf.Stat()
	ri, rerr := rf.Stat()
	if werr != nil || rerr != nil || !os.SameFile(wi, ri) {
		return nil, errOpenFile
	}
	res, err := replayJournal(rf, ri.Size(), o.max, false)
	if err != nil {
		var d *damageError
		if errors.As(err, &d) {
			return nil, d
		}
		return nil, errOpenIO
	}
	j := &seatJournal{dir: df, syncMarker: (*os.File).Sync, file: wf, st: res.chain, size: res.good, max: o.max, now: o.now}
	if res.keyAddUsed && j.ensureKeyMarker() != nil {
		return nil, errOpenIO
	}
	j.w = wf
	if o.wrap != nil {
		j.w = o.wrap(wf)
	}
	if res.torn > 0 {
		if j.w.Truncate(res.good) != nil || j.w.Sync() != nil {
			return nil, errOpenIO
		}
	}
	j.uncertain = res.chain.uncertain()
	// What the next record's seq and prev are is the chain's; the chain was
	// built without keep, since the command holds nothing of the past.
	if j.st.seq == 0 {
		if _, err := j.append(&jHeader{Kind: jkHeader, Format: journalFormat}); err != nil {
			return nil, errOpenIO
		}
		if df.Sync() != nil {
			return nil, errOpenIO
		}
	}
	if res.torn > 0 {
		if _, err := j.append(&jTorn{Kind: jkTorn, Cut: res.torn}); err != nil {
			return nil, errOpenIO
		}
	}
	ok = true
	return j, nil
}

// openJournalFolder makes dir when it is missing and opens it, refusing a
// link, a file that is not a folder, a folder of another owner and one that
// group or other can write.
func openJournalFolder(dir string) (*os.File, error) {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if os.Mkdir(dir, 0o700) != nil {
			return nil, errOpenFolder
		}
		p, err := os.Open(filepath.Dir(dir))
		if err != nil {
			return nil, errOpenIO
		}
		serr := p.Sync()
		p.Close()
		if serr != nil {
			return nil, errOpenIO
		}
	} else if err != nil {
		return nil, errOpenFolder
	}
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, errOpenFolder
	}
	f := os.NewFile(uintptr(fd), "folder")
	fi, err := f.Stat()
	if err != nil || !fi.IsDir() || !ownedByUs(fi) || fi.Mode().Perm()&0o022 != 0 {
		f.Close()
		return nil, errOpenFolder
	}
	return f, nil
}

// ownedByUs reports whether the process's user owns the file.
func ownedByUs(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

func lockJournal(fd int) error {
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errOpenLocked
		}
		return errOpenIO
	}
	return nil
}

// openJournalFile opens a journal file in the folder df, without
// following a link and without waiting on a pipe, and refuses what is not a
// regular file of this user with a mode of 0600 or less. With lock it takes
// the exclusive lock, and refuses a second writer.
func openJournalFile(df *os.File, name string, flags int, mode uint32, lock bool) (*os.File, error) {
	fd, err := syscall.Openat(int(df.Fd()), name,
		flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, errOpenFile
	}
	if lock {
		if err := lockJournal(fd); err != nil {
			syscall.Close(fd)
			return nil, err
		}
	}
	if syscall.SetNonblock(fd, false) != nil {
		syscall.Close(fd)
		return nil, errOpenIO
	}
	f := os.NewFile(uintptr(fd), "journal")
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !ownedByUs(fi) || fi.Mode().Perm()&^0o600 != 0 {
		f.Close()
		return nil, errOpenFile
	}
	return f, nil
}

// journalReason is the fixed reason a refused open is logged with: a word
// of the refusal, never a path or a byte of the file.
func journalReason(err error) string {
	var oe *openError
	var de *damageError
	switch {
	case errors.As(err, &oe):
		return oe.reason
	case errors.As(err, &de):
		return "the file is damaged (" + de.why + ")"
	}
	return errOpenIO.reason
}
