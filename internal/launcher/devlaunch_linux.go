//go:build linux && ataniq_devlaunch

package launcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/unitid"
)

// The waiver-uses record of a dev launch build (dev launch note 5.2): a
// hash-chained, run-anchored file of canonical JSON lines under
// Layout.LauncherState that names every dev waiver the launcher accepted, every
// start with its card and its build hashes, every stop, every refused start and
// the waiver's expiry. The launcher writes it because it is the one party a
// daemon cannot talk past. This file holds the whole of it: the lines and their
// replay, the store, and the printer of `ataniq-launcher devlaunch uses`. The
// untagged files make one call each; a release build has devlaunch_off_linux.go,
// whose calls read and write nothing.
//
// The chain, the run anchor, the torn tail and the one-ahead repair are the
// consumed record's (N2 3.4), written again here because that store's
// primitives are bound to its own file and its own domain. The consumed
// record's lock already makes the launcher the one writer, so the store takes
// none.

// The names of the record, its run anchor and its torn tail, and its codec's
// words. The folders come only from the layout.
const (
	usesFileName = "waiver-uses.v1.jsonl"
	usesHeadName = "waiver-uses.head"
	usesTornName = "waiver-uses.torn"
	usesFormat   = "ataniq-launcher-waiver-uses"
	usesVersion  = 1
	// usesDomain starts the chain hash of every line after the header.
	usesDomain = "ataniq.launcher.waiver-uses.v1\x00"
	// usesTimeLayout is the form of `at`: UTC to the second.
	usesTimeLayout = "2006-01-02T15:04:05Z"
	// maxUsesLine is the most bytes of a line, without its LF.
	maxUsesLine = 4 << 10
	// maxUsesFile is the most bytes of the file: a line that would pass it is
	// not written, and the store is then full.
	maxUsesFile = 64 << 20
)

// The kinds of line.
const (
	usesKindSeen    = "waiver-seen"
	usesKindStart   = "start"
	usesKindStop    = "stop"
	usesKindRefused = "refused"
	usesKindExpired = "expired"
)

// The values of the members that name a party or an operation.
const (
	usesAskedByDaemon = "daemon"
	usesOpStartHolder = "start-holder"
	usesOpStartWork   = "start-workload"
	usesReleaseDev    = "dev-local"
	usesReleaseGo     = "go"
)

var (
	// errUsesFull is returned by an append that would pass the size cap.
	errUsesFull = errors.New("launcher: the waiver-uses record is full")
	// errUsesDegraded is returned by an append that the degraded mode refuses.
	errUsesDegraded = errors.New("launcher: the waiver-uses record is not trusted")
)

// usesHeader is line 1 of the file.
type usesHeader struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
}

// usesBase starts every line after the header.
type usesBase struct {
	Seq      uint64 `json:"seq"`
	PrevHash string `json:"prev_hash"`
	Kind     string `json:"kind"`
	At       string `json:"at"`
	BootID   string `json:"boot_id"`
}

func (b *usesBase) base() *usesBase { return b }

// usesRecord is any line of the file after the header.
type usesRecord interface {
	base() *usesBase
	kind() string
}

// usesSeen records a waiver the launcher accepted, once per digest.
type usesSeen struct {
	usesBase
	WaiverSHA256 string        `json:"waiver_sha256"`
	Epoch        frame.Counter `json:"epoch"`
	NotAfter     string        `json:"not_after"`
	AbsentChecks []string      `json:"absent_checks"`
}

// usesDecision is the card of the decision a lead's start carries: the launch
// record has the card's identity, hash and time, not the seat key that note 5.2
// asks for. The hash binds the card the seat signed, and the seat's journal
// names its key; a seat key ID here would be the daemon's word, which the home
// copies unchecked.
type usesDecision struct {
	CardID     string `json:"card_id"`
	CardSHA256 string `json:"card_sha256"`
	DecidedAt  string `json:"decided_at"`
}

// usesBuilds are the hashes of the two executables a start names, as the waiver
// lists them, which the policy has just proven equal to the executables.
type usesBuilds struct {
	Ataniqd string `json:"ataniqd"`
	Holder  string `json:"ataniq-holder"`
}

// usesStart records a start-holder that reached the consumed record's door.
type usesStart struct {
	usesBase
	Launch       launchRef     `json:"launch"`
	Project      string        `json:"project"`
	Role         string        `json:"role"`
	Units        []string      `json:"units"`
	WaiverSHA256 string        `json:"waiver_sha256"`
	Decision     *usesDecision `json:"decision"`
	Builds       usesBuilds    `json:"builds"`
	Release      string        `json:"release"`
}

// usesStop records a signal the launcher delivered.
type usesStop struct {
	usesBase
	Launch  launchRef `json:"launch"`
	Unit    string    `json:"unit"`
	Signal  string    `json:"signal"`
	AskedBy string    `json:"asked_by"`
}

// usesRefused records a refused start of a launch the home signed.
type usesRefused struct {
	usesBase
	Op     string    `json:"op"`
	Launch launchRef `json:"launch"`
	Code   string    `json:"code"`
	Detail string    `json:"detail"`
}

// usesOpen is a launch that was open when a waiver expired.
type usesOpen struct {
	Intent    string        `json:"intent"`
	RoleEpoch frame.Counter `json:"role_epoch"`
	Role      string        `json:"role"`
}

// usesExpired records that the newest waiver's time passed: the launches that
// were open then, or null while the consumed record was not trusted.
type usesExpired struct {
	usesBase
	WaiverSHA256 string     `json:"waiver_sha256"`
	NotAfter     string     `json:"not_after"`
	Launches     []usesOpen `json:"launches"`
}

func (*usesSeen) kind() string    { return usesKindSeen }
func (*usesStart) kind() string   { return usesKindStart }
func (*usesStop) kind() string    { return usesKindStop }
func (*usesRefused) kind() string { return usesKindRefused }
func (*usesExpired) kind() string { return usesKindExpired }

// newUsesRecord returns an empty line of the kind, or nil.
func newUsesRecord(kind string) usesRecord {
	switch kind {
	case usesKindSeen:
		return &usesSeen{}
	case usesKindStart:
		return &usesStart{}
	case usesKindStop:
		return &usesStop{}
	case usesKindRefused:
		return &usesRefused{}
	case usesKindExpired:
		return &usesExpired{}
	}
	return nil
}

// usesChainHash is the chain hash of a line without its LF.
func usesChainHash(line []byte) string {
	h := sha256.New()
	h.Write([]byte(usesDomain))
	h.Write(line)
	return hex.EncodeToString(h.Sum(nil))
}

// encodeUses returns the canonical bytes of v and one LF.
func encodeUses(v any) ([]byte, error) {
	b, err := frame.Marshal(v, maxUsesLine)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// decodeUses reads one line (without its LF) strictly: canonical bytes, no
// unknown or missing member, a kind of the table.
func decodeUses(line []byte) (usesRecord, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(line, &members); err != nil {
		return nil, errors.New("the line is not a JSON object")
	}
	var kind string
	if raw, ok := members["kind"]; !ok || json.Unmarshal(raw, &kind) != nil {
		return nil, errors.New("the line has no kind")
	}
	r := newUsesRecord(kind)
	if r == nil {
		return nil, errors.New("the line has an unknown kind")
	}
	if err := frame.Unmarshal(line, r, maxUsesLine); err != nil {
		return nil, errors.New("the line is not the canonical form of a " + kind + " line")
	}
	return r, nil
}

// parseUsesTime reads the form of `at`, and only that form.
func parseUsesTime(s string) (time.Time, error) {
	t, err := time.Parse(usesTimeLayout, s)
	if err != nil || t.Format(usesTimeLayout) != s {
		return time.Time{}, errors.New("a time is not YYYY-MM-DDTHH:MM:SSZ")
	}
	return t, nil
}

// usesRefusedKey is what the store deduplicates a refused line by.
type usesRefusedKey struct {
	op     string
	launch launchRef
	code   string
}

// usesStopKey is what the store deduplicates a stop line by: a signal to a unit
// of a launch, by the party that asked.
type usesStopKey struct {
	launch       launchRef
	unit, signal string
	askedBy      string
}

// usesSeenInfo is what the replay keeps of a waiver-seen line.
type usesSeenInfo struct {
	epoch    uint64
	notAfter time.Time
}

// usesState is the replayed file: the head, and what the rules and the hooks
// need to know of the lines before it.
type usesState struct {
	headSeq  uint64
	headHash string
	// prevHash is the prev_hash of the newest line: the chain hash before the
	// head, or "" while the file holds only its header.
	prevHash string
	records  int
	// lastBoot is the boot of the newest line, or "".
	lastBoot string
	// maxAt is the highest `at` of any line, not the last line's: a refused
	// line written while the clock was set back carries an earlier time and
	// must not lower the bar the next start is compared with.
	maxAt time.Time
	seen  map[string]*usesSeenInfo
	// newest is the digest of the seen waiver with the highest epoch, or "".
	newest  string
	expired map[string]bool
	refused map[usesRefusedKey]bool
	// stops are the stop lines the file holds, one entry for each key: the
	// store writes no second line of a key, and a file that holds repeats
	// (written before the store knew this key) replays all the same.
	stops map[usesStopKey]bool
}

func newUsesState(header []byte) (*usesState, error) {
	var h usesHeader
	if err := frame.Unmarshal(header, &h, maxUsesLine); err != nil {
		return nil, errors.New("the header is not canonical")
	}
	if h.Format != usesFormat || h.Version != usesVersion {
		return nil, errors.New("the header is not a waiver-uses header")
	}
	return &usesState{
		headHash: headerHash(header), seen: map[string]*usesSeenInfo{}, expired: map[string]bool{},
		refused: map[usesRefusedKey]bool{}, stops: map[usesStopKey]bool{},
	}, nil
}

// accept checks a line against the state without changing it: the sequence
// number and chain hash, the form of the base members, then the rules of its
// kind. It returns the function that applies the line. line is the line without
// its LF.
func (s *usesState) accept(r usesRecord, line []byte) (commit func(), err error) {
	b := r.base()
	switch {
	case b.Seq != s.headSeq+1:
		return nil, fmt.Errorf("seq %d follows %d", b.Seq, s.headSeq)
	case b.PrevHash != s.headHash:
		return nil, errors.New("prev_hash is not the chain hash of the line before")
	case b.Kind != r.kind():
		return nil, errors.New("kind is not the line's")
	case !validBootID(b.BootID):
		return nil, errors.New("boot_id is not a boot identity")
	}
	at, err := parseUsesTime(b.At)
	if err != nil {
		return nil, err
	}
	apply, err := s.acceptKind(r)
	if err != nil {
		return nil, err
	}
	hash := usesChainHash(line)
	return func() {
		apply()
		s.headSeq, s.prevHash, s.headHash = b.Seq, b.PrevHash, hash
		s.records++
		s.lastBoot = b.BootID
		if at.After(s.maxAt) {
			s.maxAt = at
		}
	}, nil
}

// validDecision reports whether a decision's three members are well formed.
func validDecision(d usesDecision) bool {
	_, err := parseUsesTime(d.DecidedAt)
	return d.CardID != "" && len(d.CardID) <= 64 && isLowerHex(d.CardSHA256, 64) && err == nil
}

func (s *usesState) acceptKind(r usesRecord) (func(), error) {
	switch r := r.(type) {
	case *usesSeen:
		notAfter, err := parseUsesTime(r.NotAfter)
		switch {
		case !isLowerHex(r.WaiverSHA256, 64) || r.Epoch < 1 || err != nil:
			return nil, errors.New("a waiver-seen line names no waiver")
		case s.seen[r.WaiverSHA256] != nil:
			return nil, errors.New("the waiver was seen already")
		case len(r.AbsentChecks) > 16 || !slices.IsSorted(r.AbsentChecks):
			return nil, errors.New("absent_checks are not a short sorted list")
		}
		return func() {
			s.seen[r.WaiverSHA256] = &usesSeenInfo{epoch: uint64(r.Epoch), notAfter: notAfter}
			if n := s.seen[s.newest]; n == nil || uint64(r.Epoch) >= n.epoch {
				s.newest = r.WaiverSHA256
			}
		}, nil
	case *usesStart:
		role, roleErr := unitid.ClassifyRole(r.Role)
		switch {
		case !validLaunchRef(r.Launch) || r.Project == "" || r.Role == "" || len(r.Units) != 2 || r.Units[0] == "" || r.Units[1] == "":
			return nil, errors.New("a start line names no launch")
		case !isLowerHex(r.WaiverSHA256, 64) || s.seen[r.WaiverSHA256] == nil:
			return nil, errors.New("a start line names a waiver that was not seen")
		case roleErr != nil || (role != unitid.RoleLead && role != unitid.RoleCoordinator):
			return nil, errors.New("a start line's role is not a lead or a coordinator")
		case role == unitid.RoleLead && r.Decision == nil:
			return nil, errors.New("a lead's start line has no decision")
		case r.Decision != nil && !validDecision(*r.Decision):
			return nil, errors.New("a start line's decision is not a card")
		case !isLowerHex(r.Builds.Ataniqd, 64) || !isLowerHex(r.Builds.Holder, 64):
			return nil, errors.New("a start line's builds are not hashes")
		case r.Release != usesReleaseDev && r.Release != usesReleaseGo:
			return nil, errors.New("a start line's release is not dev-local or go")
		}
	case *usesStop:
		switch {
		case !validLaunchRef(r.Launch) || r.Unit == "":
			return nil, errors.New("a stop line names no launch or unit")
		case r.Signal != "SIGTERM" && r.Signal != "SIGKILL":
			return nil, errors.New("a stop line's signal is not SIGTERM or SIGKILL")
		case r.AskedBy != usesAskedByDaemon:
			return nil, errors.New("a stop line's asked_by is not a party that asks")
		}
		key := usesStopKey{r.Launch, r.Unit, r.Signal, r.AskedBy}
		return func() { s.stops[key] = true }, nil
	case *usesRefused:
		switch {
		case r.Op != usesOpStartHolder && r.Op != usesOpStartWork:
			return nil, errors.New("a refused line's op is not a start")
		case !validLaunchRef(r.Launch) || r.Code == "" || len(r.Code) > 64:
			return nil, errors.New("a refused line names no launch or code")
		}
		key := usesRefusedKey{r.Op, r.Launch, r.Code}
		return func() { s.refused[key] = true }, nil
	case *usesExpired:
		notAfter, err := parseUsesTime(r.NotAfter)
		seen := s.seen[r.WaiverSHA256]
		switch {
		case err != nil || seen == nil || !seen.notAfter.Equal(notAfter):
			return nil, errors.New("an expired line names a waiver that was not seen")
		case s.expired[r.WaiverSHA256]:
			return nil, errors.New("the waiver expired already")
		}
		for _, o := range r.Launches {
			if !isLowerHex(o.Intent, 32) || o.RoleEpoch < 1 || o.Role == "" {
				return nil, errors.New("an expired line names an open launch that is not one")
			}
		}
		return func() { s.expired[r.WaiverSHA256] = true }, nil
	default:
		return nil, errors.New("not a line")
	}
	return func() {}, nil
}

// replayUses rebuilds the state of a file whose last line has its LF: the
// header, then every line. The error names the first line that fails and never
// shows its content; badLine is that line's number, 1 for the header, and 0 for
// a file that is not whole lines.
func replayUses(file []byte) (st *usesState, badLine int, err error) {
	if len(file) == 0 || file[len(file)-1] != '\n' {
		return nil, 0, errors.New("the file does not end in an LF")
	}
	ls := bytes.Split(file[:len(file)-1], []byte{'\n'})
	if st, err = newUsesState(ls[0]); err != nil {
		return nil, 1, fmt.Errorf("line 1: %w", err)
	}
	for i, line := range ls[1:] {
		n := i + 2
		if len(line) > maxUsesLine {
			return nil, n, fmt.Errorf("line %d is over %d bytes", n, maxUsesLine)
		}
		r, err := decodeUses(line)
		if err != nil {
			return nil, n, fmt.Errorf("line %d: %w", n, err)
		}
		commit, err := st.accept(r, line)
		if err != nil {
			return nil, n, fmt.Errorf("line %d: %w", n, err)
		}
		commit()
	}
	return st, 0, nil
}

// readUsesAnchor reads the run anchor from the run folder rd: absent, present,
// or present and unreadable.
func readUsesAnchor(rd *os.File) (a anchorFile, present bool, err error) {
	f, err := openAt(rd, usesHeadName, unix.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return anchorFile{}, false, nil
		}
		return anchorFile{}, true, err
	}
	defer f.Close()
	if err := checkPrivate(f); err != nil {
		return anchorFile{}, true, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 1024))
	if err != nil || len(b) == 0 || b[len(b)-1] != '\n' {
		return anchorFile{}, true, errors.New("the run anchor is not a line")
	}
	if err := frame.Unmarshal(b[:len(b)-1], &a, 1024); err != nil || !validBootID(a.BootID) || !isLowerHex(a.Hash, 64) {
		return anchorFile{}, true, errors.New("the run anchor is not canonical")
	}
	return a, true, nil
}

// usesStore is the open record: its file, its replayed state and whether the
// launcher may trust it. The server's mutex orders every call.
type usesStore struct {
	cfg    *Config
	bootID string
	sd, rd *os.File // the state and run folders
	file   *os.File // the record, for appends
	st     *usesState
	size   int64
	max    int64

	// now is the store's clock: the wall clock, which only a test of this
	// package replaces. sync makes a file durable; it is separate from the
	// consumed record's, so a test fails one record and not the other.
	now  func() time.Time
	sync func(*os.File) error

	// degraded is set when the chain or the anchor does not agree, or the file
	// cannot be read within its size: nothing is written, starts are refused
	// and stops are served. why says in a few words what disagreed.
	degraded bool
	why      string
	// failed is set by a write that did not complete; the record is then not
	// appended to again until the launcher is restarted.
	failed error
	// full is set by a line that would pass the size cap.
	full bool
}

// openUses opens the record: the folders exist already, made by the consumed
// store, and are opened again under the trust root's rules. A failure of the
// folders or of the file is the error; a record whose chain or anchor does not
// agree is a degraded store, not an error.
func openUses(cfg *Config) (u *usesStore, err error) {
	u = &usesStore{cfg: cfg, now: time.Now, sync: func(f *os.File) error { return f.Sync() }, max: maxUsesFile}
	defer func() {
		if err != nil {
			u.Close()
			u = nil
		}
	}()
	if u.bootID, err = cfg.Clock.BootID(); err != nil || !validBootID(u.bootID) {
		return u, errors.New("launcher: the boot identity is not readable")
	}
	stateRel, err := relOf(cfg.Layout.LauncherState)
	if err != nil {
		return u, err
	}
	runRel, err := relOf(cfg.Layout.LauncherRun)
	if err != nil {
		return u, err
	}
	if u.sd, err = openFolder(cfg.Root, stateRel, stateFolderMode); err != nil {
		return u, err
	}
	if u.rd, err = openFolder(cfg.Root, runRel, runFolderMode); err != nil {
		return u, err
	}
	if err = u.openFile(); err != nil {
		return u, err
	}
	if err = u.decide(); err != nil {
		return u, err
	}
	return u, nil
}

// openFile opens the record for appends, creating it with its header, and
// replays it. A torn last line is moved aside and cut: an append that was not
// synced never led to a start.
func (u *usesStore) openFile() error {
	f, err := openAt(u.sd, usesFileName, unix.O_RDWR|unix.O_APPEND|unix.O_CREAT, consumedFileMode)
	if err != nil {
		return err
	}
	u.file = f
	if err := checkPrivate(f); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, u.max+1))
	if err != nil {
		return errors.New("launcher: the waiver-uses record cannot be read")
	}
	if int64(len(data)) > u.max {
		u.degrade("the file is over its size")
		return nil
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		keep := bytes.LastIndexByte(data, '\n') + 1
		if err := u.moveTorn(data[keep:]); err != nil {
			return err
		}
		if err := f.Truncate(int64(keep)); err != nil {
			return err
		}
		if err := u.sync(f); err != nil {
			return err
		}
		data = data[:keep]
	}
	u.size = int64(len(data))
	if len(data) == 0 {
		return u.writeHeader()
	}
	st, _, err := replayUses(data)
	if err != nil {
		u.degrade("the chain is broken: " + err.Error())
		return nil
	}
	u.st = st
	return nil
}

// moveTorn writes the torn tail to the side file, replacing an older one.
func (u *usesStore) moveTorn(tail []byte) error {
	t, err := openAt(u.sd, usesTornName, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, consumedFileMode)
	if err != nil {
		return err
	}
	defer t.Close()
	if _, err := t.Write(tail); err != nil {
		return err
	}
	if err := u.sync(t); err != nil {
		return err
	}
	return u.sync(u.sd)
}

// writeHeader writes the header of a new record and makes it and its folder
// durable.
func (u *usesStore) writeHeader() error {
	line, err := encodeUses(usesHeader{Format: usesFormat, Version: usesVersion})
	if err != nil {
		return err
	}
	if _, err := u.file.Write(line); err != nil {
		return err
	}
	if err := u.sync(u.file); err != nil {
		return err
	}
	if err := u.sync(u.sd); err != nil {
		return err
	}
	st, err := newUsesState(line[:len(line)-1])
	if err != nil {
		return err
	}
	u.st = st
	u.size = int64(len(line))
	return nil
}

func (u *usesStore) degrade(why string) {
	u.degraded = true
	if u.why == "" {
		u.why = why
	}
}

// writeAnchor replaces the run anchor with the head of the record: a temporary
// file in the same folder, synced, renamed over it, and the folder synced.
func (u *usesStore) writeAnchor() error {
	line, err := encodeUses(anchorFile{BootID: u.bootID, Hash: u.st.headHash, Seq: u.st.headSeq})
	if err != nil {
		return err
	}
	const tmp = usesHeadName + ".tmp"
	f, err := openAt(u.rd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, consumedFileMode)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	serr := u.sync(f)
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	if err := unix.Renameat(int(u.rd.Fd()), tmp, int(u.rd.Fd()), usesHeadName); err != nil {
		return err
	}
	return u.sync(u.rd)
}

// decide applies the anchor rules to the replayed record, as the consumed
// record's do. Anything that disagrees is the degraded mode: nothing is
// written, starts are refused and stops are served.
func (u *usesStore) decide() error {
	if u.degraded {
		return nil
	}
	a, present, aerr := readUsesAnchor(u.rd)
	switch {
	case aerr != nil:
		u.degrade("the run anchor cannot be read")
	case present && a.BootID != u.bootID:
		u.degrade("the run anchor is of another boot")
	case present:
		switch {
		case a.Seq == u.st.headSeq && a.Hash == u.st.headHash:
		case a.Seq+1 == u.st.headSeq && u.st.prevHash == a.Hash:
			// One line ahead of the anchor: the append was synced and the
			// anchor was not written. The one repair.
			return u.writeAnchor()
		default:
			u.degrade("the record's head is not the run anchor's")
		}
	case u.st.lastBoot == u.bootID:
		u.degrade("the run anchor is missing within the boot")
	default:
		// A new boot, or a new file: the anchor is the head.
		return u.writeAnchor()
	}
	return nil
}

// append adds a line: it takes the next sequence number, the chain hash of the
// line before, the store's clock and the boot, checks the line against the
// state, writes it with O_APPEND and syncs the file before it returns, then
// replaces the run anchor. A line that would pass the size cap is not written
// and the store is then full; a write that does not complete leaves the record
// closed to further appends until a restart replays it.
func (u *usesStore) append(r usesRecord) error {
	switch {
	case u.degraded:
		return errUsesDegraded
	case u.failed != nil:
		return u.failed
	case u.full:
		return errUsesFull
	}
	b := r.base()
	b.Seq, b.PrevHash, b.Kind = u.st.headSeq+1, u.st.headHash, r.kind()
	b.At, b.BootID = u.now().UTC().Format(usesTimeLayout), u.bootID
	line, err := encodeUses(r)
	if err != nil {
		return fmt.Errorf("launcher: the waiver-uses record cannot encode a %s line: %w", r.kind(), err)
	}
	commit, err := u.st.accept(r, line[:len(line)-1])
	if err != nil {
		return fmt.Errorf("launcher: the waiver-uses record refuses a %s line: %w", r.kind(), err)
	}
	if u.size+int64(len(line)) > u.max {
		u.full = true
		return errUsesFull
	}
	if n, err := u.file.Write(line); err != nil || n != len(line) {
		u.failed = fmt.Errorf("launcher: the waiver-uses record cannot be written: %v", err)
		return u.failed
	}
	if err := u.sync(u.file); err != nil {
		u.failed = fmt.Errorf("launcher: the waiver-uses record cannot be synced: %v", err)
		return u.failed
	}
	commit()
	u.size += int64(len(line))
	if err := u.writeAnchor(); err != nil {
		u.failed = fmt.Errorf("launcher: the waiver-uses run anchor cannot be written: %v", err)
		return u.failed
	}
	return nil
}

// Close releases the files.
func (u *usesStore) Close() {
	if u == nil {
		return
	}
	for _, f := range []*os.File{u.file, u.rd, u.sd} {
		if f != nil {
			f.Close()
		}
	}
}

// The calls the untagged files make. Each is one line there; the logic is here.

// absentG12 is the check a waiver lists while its build is a dev-local one: a
// start under such a waiver says release "dev-local", else "go".
const absentG12 = "g12-go"

// nowSecond is the store's clock to the second, the precision of `at`.
func (u *usesStore) nowSecond() time.Time { return u.now().UTC().Truncate(time.Second) }

// check is the last step of the activation gate, at both starts. In this order:
// the store is open, trusted, not failed and not full (record-rollback or
// unavailable); the host shows no production marker under Config.Root, for the
// launcher's own expected path (trust-root, with the marker in the detail); and
// the store's clock is not before the highest time of the file
// (activation-invalid, "clock-back"). The first failure refuses the start with
// no unit, no append to the consumed record, no folder and no go-file.
func (u *usesStore) check(rc *reqCtx) *Refusal {
	switch {
	case u.degraded:
		return refuse(brokerwire.CodeRecordRollback, "waiver-uses record: %s", u.why)
	case u.failed != nil:
		return refuse(brokerwire.CodeUnavailable, "the waiver-uses record cannot be written")
	case u.full:
		return refuse(brokerwire.CodeUnavailable, "the waiver-uses record is full")
	}
	l := rc.cfg.Layout
	if err := hostlayout.CheckHost(os.DirFS(rc.cfg.Root), path.Join(l.LibDir, l.LauncherExe)); err != nil {
		var hr *hostlayout.Refusal
		if errors.As(err, &hr) {
			return refuse(brokerwire.CodeTrustRoot, "%s: %s: %s", hr.Code, hr.Marker, hr.Detail)
		}
		return refuse(brokerwire.CodeTrustRoot, "%s: the host cannot be checked", hostlayout.CodeProductionHost)
	}
	if u.nowSecond().Before(u.st.maxAt) {
		return refuse(brokerwire.CodeActivationInvalid, "clock-back: the clock is before the last waiver-uses line")
	}
	return nil
}

// beforeStart is the record-before-start of start-holder: after step 6, so
// after every refusal that sends nothing and before the activation epoch and
// the consumed line, it appends a waiver-seen line when the accepted waiver has
// none and then the start line, each synced and anchored. A failure refuses
// the start unavailable with nothing appended to the consumed record and no
// folder, go-file or unit made: no dev unit is ever sent without its start line
// on disk. The line may name a launch whose later step failed; the refused line
// or the consumed record says so.
func (u *usesStore) beforeStart(rc *reqCtx, v launchrec.Verified, act *activation.Verified) *Refusal {
	fail := func(err error) *Refusal {
		if errors.Is(err, errUsesFull) {
			return refuse(brokerwire.CodeUnavailable, "the waiver-uses record is full")
		}
		return refuse(brokerwire.CodeUnavailable, "the waiver-uses record cannot be written")
	}
	w := act.Record.Waiver
	if u.st.seen[act.Digest] == nil {
		err := u.append(&usesSeen{WaiverSHA256: act.Digest, Epoch: frame.Counter(act.Record.ActivationEpoch),
			NotAfter: w.NotAfter, AbsentChecks: append([]string{}, w.AbsentChecks...)})
		if err != nil {
			return fail(err)
		}
	}
	start := &usesStart{
		Launch: launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}, Project: v.Key.Project, Role: v.Role,
		Units: []string{v.HolderUnit, v.WorkloadUnit}, WaiverSHA256: act.Digest,
		Builds:  usesBuilds{Ataniqd: act.Record.Builds.Ataniqd, Holder: act.Record.Builds.Holder},
		Release: usesReleaseGo,
	}
	if v.Decision != nil {
		start.Decision = &usesDecision{CardID: v.Decision.CardID, CardSHA256: v.Decision.CardSHA256, DecidedAt: v.Decision.DecidedAt}
	}
	if slices.Contains(w.AbsentChecks, absentG12) {
		start.Release = usesReleaseDev
	}
	if err := u.append(start); err != nil {
		return fail(err)
	}
	return nil
}

// note is the one call at the end of handle, after the operation and before
// its reply, so an accepted signal's answer waits for its stop line (a file
// sync, then the anchor's): latency only, since the signal is delivered and its
// answer does not depend on the append. It appends, in this order:
//
//   - an expired line, at every request whatever its kind, when the newest seen
//     waiver's not_after is at or before the store's clock and that waiver has
//     none;
//   - a refused line for a start-holder or start-workload that was refused,
//     only when its line verifies by verifyStop (a home-signed record of this
//     instance and boot: anything else appends nothing) and only when no
//     refused line of the file has the same (op, launch, code), so a daemon
//     cannot grow root's file by repeating or alternating refusals;
//   - a stop line for an accepted signal, only when no stop line of the file
//     has the same (launch, unit, signal, party that asked): at most one per
//     launch, unit, signal and party, so a daemon cannot grow root's file by
//     repeating a signal to a unit that outlives it (a launch is bound to one
//     boot, so the bound is per boot too).
//
// Nothing else appends. A stop is never refused, delayed or changed by the
// store: a failed append marks the store failed (later starts are refused) and
// the answer stands.
func (u *usesStore) note(rc *reqCtx, kind byte, req brokerwire.Request, ok *brokerwire.OK, ref *Refusal) {
	if u.degraded {
		// Nothing is written, and a record that did not replay has no state.
		return
	}
	u.expire(rc)
	switch kind {
	case brokerwire.KindStartHolder:
		if ref != nil {
			u.refused(rc, usesOpStartHolder, req.(*brokerwire.StartHolderRequest).Line, ref)
		}
	case brokerwire.KindStartWorkload:
		if ref != nil {
			u.refused(rc, usesOpStartWork, req.(*brokerwire.StartRequest).Line, ref)
		}
	case brokerwire.KindSignal:
		if ref == nil {
			u.stopped(rc, req.(*brokerwire.SignalRequest))
		}
	}
}

// expire appends the expired line of the newest seen waiver once its time has
// come, listing the launches that are open as root's consumed record shows
// them (null while that record is not trusted).
func (u *usesStore) expire(rc *reqCtx) {
	n := u.st.seen[u.st.newest]
	if n == nil || u.st.expired[u.st.newest] || u.nowSecond().Before(n.notAfter) {
		return
	}
	u.append(&usesExpired{WaiverSHA256: u.st.newest, NotAfter: n.notAfter.Format(usesTimeLayout), Launches: openLaunches(rc.s.store)})
}

// openLaunches lists the launches that have a name sent and not closed, in the
// order they were consumed; nil when the consumed record is not trusted.
func openLaunches(c *consumedStore) []usesOpen {
	if c.degraded || c.st == nil {
		return nil
	}
	out := []usesOpen{}
	for _, l := range c.st.launches {
		for _, n := range l.names {
			if n.sent && n.closed == "" {
				out = append(out, usesOpen{Intent: l.launchID.Intent, RoleEpoch: l.launchID.RoleEpoch, Role: l.role})
				break
			}
		}
	}
	return out
}

// refused appends the refused line of a refusal, once per (op, launch, code).
func (u *usesStore) refused(rc *reqCtx, op, line string, ref *Refusal) {
	v, bad := rc.verifyStop(line)
	if bad != nil {
		return
	}
	launch := launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}
	if u.st.refused[usesRefusedKey{op, launch, ref.Code}] {
		return
	}
	u.append(&usesRefused{Op: op, Launch: launch, Code: ref.Code, Detail: ref.Detail})
}

// stopped appends the stop line of an accepted signal, once per launch, unit,
// signal and party that asked: a later signal of the same key is delivered and
// answered as ever and writes nothing, so a daemon that keeps signalling a unit
// that outlives it cannot grow root's file. The broker's only caller is the
// daemon: the control journal says whether a card, a brake or root's admin
// socket asked. Note 5.2 asks the line for who asked (card, brake, expiry,
// admin), which the broker's signal request does not say, so asked_by is
// "daemon"; devlaunch-expiry writes "expiry" for the launcher's own stops.
func (u *usesStore) stopped(rc *reqCtx, req *brokerwire.SignalRequest) {
	v, bad := rc.verifyStop(req.Line)
	if bad != nil {
		return
	}
	launch := launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}
	if u.st.stops[usesStopKey{launch, req.Name, req.Signal, usesAskedByDaemon}] {
		return
	}
	u.append(&usesStop{Launch: launch, Unit: req.Name, Signal: req.Signal, AskedBy: usesAskedByDaemon})
}

// usesBootID reads the current boot for the printer. Only a test of this
// package replaces it.
var usesBootID = func() (string, error) { return SystemClock{}.BootID() }

// isMissing reports whether a trust-root error says that a folder does not exist.
func isMissing(err error) bool {
	var te *trustError
	return errors.As(err, &te) && te.rule == "does not exist"
}

// PrintWaiverUses writes the waiver-uses record of root's launcher folders to w:
// every complete line verbatim, then one summary line with the chain's verdict
// and the run anchor's. It is the body of `ataniq-launcher devlaunch uses`, which
// is root's. It reads only, through the trust root's rules, takes no lock and
// never cuts a torn tail, so it is safe beside a running launcher: the anchor
// is read before the file, so an append that lands between the two reads makes
// the file at most one line ahead of the anchor, which the verdict accepts. A
// file that does not pass the rules is an error and nothing is printed; a broken
// chain prints the lines before the break and then an error that names the line
// number and never its content.
func PrintWaiverUses(root string, l hostlayout.Layout, w io.Writer) error {
	stateRel, err := relOf(l.LauncherState)
	if err != nil {
		return err
	}
	runRel, err := relOf(l.LauncherRun)
	if err != nil {
		return err
	}
	boot, err := usesBootID()
	if err != nil || !validBootID(boot) {
		return errors.New("waiver-uses: the boot identity is not readable")
	}
	sd, err := openTrusted(root, stateRel, classDir)
	if err != nil {
		if isMissing(err) {
			_, err = fmt.Fprintln(w, "waiver-uses: no record yet")
		}
		return err
	}
	defer sd.Close()
	anchor, present, aerr := readUsesAnchorAt(root, runRel)
	f, err := openAt(sd, usesFileName, unix.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			_, err = fmt.Fprintln(w, "waiver-uses: no record yet")
		}
		return err
	}
	defer f.Close()
	if err := checkPrivate(f); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxUsesFile+1))
	if err != nil || len(data) > maxUsesFile {
		return errors.New("waiver-uses: the file cannot be read within its size")
	}
	if len(data) == 0 {
		_, err = fmt.Fprintln(w, "waiver-uses: no record yet")
		return err
	}
	shown, torn := data, false
	if data[len(data)-1] != '\n' {
		shown, torn = data[:bytes.LastIndexByte(data, '\n')+1], true
	}
	if len(shown) == 0 {
		return errors.New("waiver-uses: the file has no complete line yet")
	}
	st, bad, err := replayUses(shown)
	if err != nil {
		if bad > 1 {
			// The lines before the break.
			w.Write(bytes.Join(bytes.SplitAfterN(shown, []byte{'\n'}, bad)[:bad-1], nil))
		}
		if bad > 0 {
			return fmt.Errorf("waiver-uses: the chain breaks at line %d", bad)
		}
		return errors.New("waiver-uses: the file is not whole lines")
	}
	if _, err := w.Write(shown); err != nil {
		return err
	}
	summary := fmt.Sprintf("waiver-uses: %d records, chain whole, run anchor %s", st.records, anchorVerdict(anchor, present, aerr, boot, st))
	if torn {
		summary += "; the last line has no LF and is not shown"
	}
	_, err = fmt.Fprintln(w, summary)
	return err
}

// readUsesAnchorAt reads the run anchor below root; a run folder that does not
// exist has none.
func readUsesAnchorAt(root, runRel string) (anchorFile, bool, error) {
	rd, err := openTrusted(root, runRel, classDir)
	if err != nil {
		if isMissing(err) {
			return anchorFile{}, false, nil
		}
		return anchorFile{}, true, err
	}
	defer rd.Close()
	return readUsesAnchor(rd)
}

// anchorVerdict is the words for the run anchor of a record as the printer read
// it. The file may be one line ahead of the anchor, a launcher's append that
// landed after the anchor was read.
func anchorVerdict(a anchorFile, present bool, aerr error, boot string, st *usesState) string {
	switch {
	case aerr != nil:
		return "differs"
	case !present:
		return "absent"
	case a.BootID != boot:
		return "of another boot"
	case a.Seq == st.headSeq && a.Hash == st.headHash:
		return "agrees"
	case a.Seq+1 == st.headSeq && st.prevHash == a.Hash:
		return "agrees (one line ahead)"
	}
	return "differs"
}
