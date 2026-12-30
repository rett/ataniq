//go:build linux && ataniq_devlaunch

package launcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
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
	usesKindSeen      = "waiver-seen"
	usesKindStart     = "start"
	usesKindStop      = "stop"
	usesKindRefused   = "refused"
	usesKindInventory = "expiry-inventory"
	usesKindExpired   = "expired"
)

// The values of the members that name a party or an operation.
const (
	usesAskedByDaemon = "daemon"
	usesAskedByExpiry = "expiry"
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
	// Older launchers wrote no bound. BootID scopes this reading to one boot.
	BootLimitNS  frame.Counter `json:"boot_limit_ns,omitempty"`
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
	Intent      string        `json:"intent"`
	RoleEpoch   frame.Counter `json:"role_epoch"`
	Role        string        `json:"role"`
	Stopping    bool          `json:"stopping,omitempty"`
	Unstoppable bool          `json:"unstoppable,omitempty"`
}

func (o usesOpen) valid() bool {
	return isLowerHex(o.Intent, 32) && o.RoleEpoch > 0 && o.Role != "" && !(o.Stopping && o.Unstoppable)
}

// Eight entries fit even with a holder name, the longest coordinator role,
// a full-width epoch and an unstoppable flag on every entry.
const expiryBatch = 8

type inventoryLaunch struct {
	Holder string `json:"holder"`
	usesOpen
}

type usesInventory struct {
	usesBase
	WaiverSHA256 string            `json:"waiver_sha256"`
	Launches     []inventoryLaunch `json:"launches"`
}

// usesExpired records that a seen waiver's time passed: the launches that
// were open then, or null while the consumed record was not trusted.
type usesExpired struct {
	usesBase
	WaiverSHA256 string     `json:"waiver_sha256"`
	NotAfter     string     `json:"not_after"`
	Launches     []usesOpen `json:"launches"`
	Unstoppable  bool       `json:"unstoppable,omitempty"` // no trusted consumed-name inventory
}

func (*usesSeen) kind() string      { return usesKindSeen }
func (*usesStart) kind() string     { return usesKindStart }
func (*usesStop) kind() string      { return usesKindStop }
func (*usesRefused) kind() string   { return usesKindRefused }
func (*usesExpired) kind() string   { return usesKindExpired }
func (*usesInventory) kind() string { return usesKindInventory }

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
	case usesKindInventory:
		return &usesInventory{}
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
	seen  map[string]time.Time // waiver digest to not_after

	starts  map[string]*usesStart // holder unit to the start that named it
	expired map[string]bool
	// inventory remembers durable batches by holder until the final expired
	// line. A restart can finish a partial inventory without repeating it.
	inventory map[string]map[string]bool
	refused   map[usesRefusedKey]bool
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
		headHash: headerHash(header), seen: map[string]time.Time{}, expired: map[string]bool{},
		inventory: make(map[string]map[string]bool),
		starts:    map[string]*usesStart{}, refused: map[usesRefusedKey]bool{}, stops: map[usesStopKey]bool{},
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
		case !s.seen[r.WaiverSHA256].IsZero():
			return nil, errors.New("the waiver was seen already")
		case len(r.AbsentChecks) > 16 || !slices.IsSorted(r.AbsentChecks):
			return nil, errors.New("absent_checks are not a short sorted list")
		}
		return func() {
			s.seen[r.WaiverSHA256] = notAfter
		}, nil
	case *usesStart:
		role, roleErr := unitid.ClassifyRole(r.Role)
		switch {
		case !validLaunchRef(r.Launch) || r.Project == "" || r.Role == "" || len(r.Units) != 2 || r.Units[0] == "" || r.Units[1] == "":
			return nil, errors.New("a start line names no launch")
		case !isLowerHex(r.WaiverSHA256, 64) || s.seen[r.WaiverSHA256].IsZero():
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
		return func() { s.starts[r.Units[0]] = r }, nil
	case *usesStop:
		switch {
		case !validLaunchRef(r.Launch) || r.Unit == "":
			return nil, errors.New("a stop line names no launch or unit")
		case r.Signal != "SIGTERM" && r.Signal != "SIGKILL":
			return nil, errors.New("a stop line's signal is not SIGTERM or SIGKILL")
		case r.AskedBy != usesAskedByDaemon && r.AskedBy != usesAskedByExpiry:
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
	case *usesInventory:
		d := r.WaiverSHA256
		if s.seen[d].IsZero() || s.expired[d] || len(r.Launches) == 0 || len(r.Launches) > expiryBatch {
			return nil, errors.New("invalid expiry inventory batch")
		}
		batch := make(map[string]bool, len(r.Launches))
		for _, l := range r.Launches {
			_, purpose, err := unitid.ParseName(l.Holder)
			if err != nil || purpose != unitid.Holder || batch[l.Holder] || s.inventory[d][l.Holder] ||
				!l.usesOpen.valid() {
				return nil, errors.New("invalid or duplicate expiry inventory launch")
			}
			batch[l.Holder] = true
		}
		return func() {
			if s.inventory[d] == nil {
				s.inventory[d] = batch
			} else {
				maps.Copy(s.inventory[d], batch)
			}
		}, nil
	case *usesExpired:
		notAfter, err := parseUsesTime(r.NotAfter)
		seen := s.seen[r.WaiverSHA256]
		switch {
		case err != nil || seen.IsZero() || !seen.Equal(notAfter):
			return nil, errors.New("an expired line names a waiver that was not seen")
		case s.expired[r.WaiverSHA256]:
			return nil, errors.New("the waiver expired already")
		}
		for _, o := range r.Launches {
			if !o.valid() {
				return nil, errors.New("an expired line names an open launch that is not one")
			}
		}
		return func() {
			s.expired[r.WaiverSHA256] = true
			delete(s.inventory, r.WaiverSHA256)
		}, nil
	default:
		return nil, errors.New("not a line")
	}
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
	consumed *consumedStore
	cfg      *Config
	bootID   string
	sd, rd   *os.File // the state and run folders
	file     *os.File // the record, for appends
	st       *usesState
	size     int64
	max      int64

	// now is the store's clock: the wall clock, which only a test of this
	// package replaces. sync makes a file durable; it is separate from the
	// consumed record's, so a test fails one record and not the other.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	// waiting is rebuilt on restart, including every waiver with
	// an expired line, since that line is a snapshot, never a stop proof.
	waiting map[string]time.Time
	limits  map[string]uint64 // waiver digest to CLOCK_BOOTTIME nanoseconds
	// A failed append closes the store to writes until replay. Keep its
	// deadline in waiting, but leave stop retries to pending in the meantime.
	expiryWriteFailed map[string]bool
	pending           map[*launchInfo]*usesStart
	// First observations are immutable. Remember successful TERM delivery
	// to that exact invocation even if its audit append fails.
	termSent map[*obs]bool
	sync     func(*os.File) error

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
func openUses(cfg *Config, consumed *consumedStore) (u *usesStore, err error) {
	u = &usesStore{
		consumed: consumed,
		cfg:      cfg, now: time.Now, sleep: leadunit.SystemClock{}.Sleep, sync: (*os.File).Sync,
		pending: make(map[*launchInfo]*usesStart), max: maxUsesFile,
		expiryWriteFailed: make(map[string]bool),
		limits:            make(map[string]uint64),
		termSent:          make(map[*obs]bool),
	}
	if clock, ok := cfg.Clock.(leadunit.Clock); ok {
		u.now, u.sleep = clock.Now, clock.Sleep
	}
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
	if !u.degraded {
		u.waiting = maps.Clone(u.st.seen)
		for _, start := range u.st.starts {
			if start.BootID == u.bootID && start.BootLimitNS != 0 {
				u.capLimit(start.WaiverSHA256, uint64(start.BootLimitNS))
			}
		}
		// A legacy start has no saved reading. Bound it at the first
		// opportunity and keep its signed record usable for stops.
		for digest, end := range u.waiting {
			if _, ok := u.limits[digest]; !ok {
				u.limits[digest] = u.bootLimit(end)
			}
		}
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
	if seen, ok := r.(*usesSeen); ok {
		u.waiting[seen.WaiverSHA256] = u.st.seen[seen.WaiverSHA256]
		if _, ok := u.limits[seen.WaiverSHA256]; !ok {
			u.limits[seen.WaiverSHA256] = u.bootLimit(u.st.seen[seen.WaiverSHA256])
		}
	}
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
func (u *usesStore) check(rc *reqCtx, act *activation.Verified) *Refusal {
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
	if u.deadlinePassed(act) {
		return refuse(brokerwire.CodeActivationInvalid, "%s", activation.ReasonWaiverExpired)
	}
	return nil
}

func (u *usesStore) bootLimit(end time.Time) uint64 {
	before := u.now().UTC()
	ns, err := u.cfg.Clock.Boottime()
	at := u.now().UTC()
	left := end.Sub(at)
	if err != nil || ns == 0 || at.Before(before) || left <= 0 || ns+uint64(left) <= ns {
		return 0
	}
	return ns + uint64(left)
}

func (u *usesStore) capLimit(digest string, limit uint64) {
	if old, ok := u.limits[digest]; !ok || limit < old {
		u.limits[digest] = limit
	}
}

// remaining is negative during the stop grace. Use the earlier end for
// both TERM and KILL. An unreadable boot clock leaves no safe grace.
func (u *usesStore) remaining(digest string, end time.Time) time.Duration {
	left := end.Sub(u.now().UTC())
	limit := u.limits[digest]
	ns, err := u.cfg.Clock.Boottime()
	if limit == 0 {
		return -expiryTermWait
	}
	if err != nil || ns == 0 {
		u.limits[digest] = 0
		return -expiryTermWait
	}
	// Keep a forward step even if the wall clock moves back before the
	// checkpoint. Count any grace already spent against the boot clock.
	if left <= 0 && ns < limit {
		spent := uint64(-max(left, -expiryTermWait))
		limit = ns - min(ns, spent)
		u.limits[digest] = limit
	}
	if ns >= limit {
		return min(left, -time.Duration(min(ns-limit, uint64(expiryTermWait))))
	}
	return min(left, time.Duration(limit-ns))
}

func (u *usesStore) deadlinePassed(act *activation.Verified) bool {
	end, err := parseUsesTime(act.Record.Waiver.NotAfter)
	if err != nil || u.checkpoint(act.Digest) != 0 || u.st.expired[act.Digest] || u.st.inventory[act.Digest] != nil {
		return true
	}
	// Sample independently at the first start gate, before policy or
	// dispatch. The daemon sampled earlier. Its ceiling in beforeStart
	// means a step back between readings cannot extend either watch.
	if _, ok := u.limits[act.Digest]; !ok {
		u.limits[act.Digest] = u.bootLimit(end)
	}
	return u.remaining(act.Digest, end) <= 0
}

// beforeStart is the record-before-start of start-holder: after step 6, so
// after every refusal that sends nothing and before the activation epoch and
// the consumed line, it appends a waiver-seen line when the accepted waiver has
// none and then the start line, each synced and anchored. A failure refuses
// the start unavailable with nothing appended to the consumed record and no
// folder, go-file or unit made: no dev unit is ever sent without its start line
// on disk. The line may name a launch whose later step failed; the refused line
// or the consumed record says so.
func (u *usesStore) beforeStart(rc *reqCtx, v launchrec.Verified, act *activation.Verified, ceiling uint64) *Refusal {
	fail := func(err error) *Refusal {
		if errors.Is(err, errUsesFull) {
			return refuse(brokerwire.CodeUnavailable, "the waiver-uses record is full")
		}
		return refuse(brokerwire.CodeUnavailable, "the waiver-uses record cannot be written")
	}
	w := act.Record.Waiver
	if ceiling != 0 {
		u.capLimit(act.Digest, ceiling)
	}
	if u.st.seen[act.Digest].IsZero() {
		err := u.append(&usesSeen{WaiverSHA256: act.Digest, Epoch: frame.Counter(act.Record.ActivationEpoch),
			NotAfter: w.NotAfter, AbsentChecks: append([]string{}, w.AbsentChecks...)})
		if err != nil {
			return fail(err)
		}
	}
	start := &usesStart{
		BootLimitNS: frame.Counter(u.limits[act.Digest]),
		Launch:      launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}, Project: v.Key.Project, Role: v.Role,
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
//   - an expired line, at every request whatever its kind, for each seen
//     waiver that has reached either deadline and has no expiry line;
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
func (u *usesStore) note(rc *reqCtx, id *connIdent, kind byte, req brokerwire.Request, ref *Refusal) {
	if u.degraded {
		// Nothing is written, and a record that did not replay has no state.
		return
	}
	u.expire(rc.ctx, rc.s)
	switch kind {
	case brokerwire.KindStartHolder:
		if ref != nil {
			u.refused(rc, id, usesOpStartHolder, req.(*brokerwire.StartHolderRequest).Line, ref)
		}
	case brokerwire.KindStartWorkload:
		if ref != nil {
			u.refused(rc, id, usesOpStartWork, req.(*brokerwire.StartRequest).Line, ref)
		}
	case brokerwire.KindSignal, brokerwire.DevExpirySignal:
		if ref == nil {
			u.stopped(rc, req.(*brokerwire.SignalRequest), kind)
		}
	}
}

// expiryTermWait is the grace for SIGTERM, measured from the absolute deadline.
const expiryTermWait = 2 * time.Second

// expiryTerms shares successful TERM delivery between the two expiry paths
// for the grace period of the verified record's own waiver.
func (u *usesStore) expiryTerms(kind byte, signal, digest string) map[*obs]bool {
	if kind != brokerwire.DevExpirySignal || signal != brokerwire.SIGTERM || u.degraded {
		return nil
	}
	if !u.inGrace(digest) {
		return nil
	}
	return u.termSent
}

func (u *usesStore) inGrace(digest string) bool {
	left := u.remaining(digest, u.st.seen[digest])
	return left <= 0 && left > -expiryTermWait
}

func operationKind(kind byte) byte {
	if kind == brokerwire.DevExpirySignal {
		return brokerwire.KindSignal
	}
	return kind
}

// watchDevExpiry runs independently of broker connections. The same mutex
// orders the deadline, both starts and the daemon's stop operations.
func (s *Server) watchDevExpiry(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			s.mu.Lock()
			u := s.uses
			wait := time.Second
			if !u.degraded {
				op, end := context.WithTimeout(ctx, opTimeout)
				for launch, start := range u.pending {
					if !hasSentOpen(launch) || u.stopExpired(op, s, launch, start) == expiryGone {
						delete(u.pending, launch)
					}
				}
				u.expire(op, s)
				end()
				for digest, deadline := range u.waiting {
					if !u.expiryWriteFailed[digest] {
						wait = min(wait, u.remaining(digest, deadline))
					}
				}
			}
			s.mu.Unlock()
			if u.sleep(ctx, wait) != nil {
				return
			}
		}
	}()
	return func() { cancel(); <-done }
}

func hasSentOpen(l *launchInfo) bool {
	for _, n := range l.names {
		if n.sent && n.closed == "" {
			return true
		}
	}
	return false
}

func (u *usesStore) checkpoint(digest string) uint64 {
	if c := u.consumed; c != nil && !c.degraded && c.st != nil {
		return c.st.checkpoints[digest]
	}
	return 0
}

// checkpointDue records membership in the consumed chain, independently of
// the waiver audit and before a fence or emptiness proof can close a name.
func (u *usesStore) checkpointDue() {
	c := u.consumed
	if u.degraded || c.degraded || c.st == nil || c.failed != nil {
		return
	}
	for digest, deadline := range u.waiting {
		if u.st.expired[digest] || u.checkpoint(digest) != 0 ||
			(u.remaining(digest, deadline) > 0 && u.st.inventory[digest] == nil) {
			continue
		}
		for _, l := range c.st.launches {
			start := u.st.starts[l.holder().name]
			if !hasSentOpen(l) || (start != nil && start.WaiverSHA256 != digest) {
				continue
			}
			if err := c.appendRec(&expiryCheckpoint{WaiverSHA256: digest}, true); err != nil {
				u.failed = err
				fmt.Fprintf(os.Stderr, "ataniq-launcher: cannot checkpoint waiver expiry: %v\n", err)
			}
			break
		}
	}
}

func sentOpenAt(l *launchInfo, seq uint64) bool {
	for _, n := range l.names {
		if n.sentSeq != 0 && n.sentSeq <= seq && (n.closedSeq == 0 || n.closedSeq > seq) {
			return true
		}
	}
	return false
}

// expire snapshots open names before attempting any stop. Keep each launch
// with the waiver that authorized it, even across a renewal or restart.
func (u *usesStore) expire(ctx context.Context, s *Server) {
	u.checkpointDue()
	for digest, seen := range u.waiting {
		checkpoint := u.checkpoint(digest)
		if u.expiryWriteFailed[digest] || (checkpoint == 0 && !u.st.expired[digest] && u.st.inventory[digest] == nil && u.remaining(digest, seen) > 0) {
			continue
		}
		ex := &usesExpired{WaiverSHA256: digest, NotAfter: seen.Format(usesTimeLayout)}
		var inventory []inventoryLaunch
		if c := s.store; !c.degraded && c.st != nil {
			ex.Launches = []usesOpen{}
			for _, l := range c.st.launches {
				open := hasSentOpen(l)
				member := sentOpenAt(l, checkpoint)
				if !open && !member {
					continue
				}
				start := u.st.starts[l.holder().name]
				if start != nil && start.WaiverSHA256 != digest {
					continue
				}
				outcome := expiryUnstoppable
				if start != nil {
					if open {
						outcome = u.stopExpired(ctx, s, l, start)
					} else {
						outcome = expiryGone
					}
				}
				if (member || checkpoint == 0) && !u.st.expired[digest] && !u.st.inventory[digest][l.holder().name] {
					inventory = append(inventory, inventoryLaunch{Holder: l.holder().name, usesOpen: usesOpen{
						Intent: l.launchID.Intent, RoleEpoch: l.launchID.RoleEpoch, Role: l.role,
						Stopping: outcome == expiryStopping, Unstoppable: outcome == expiryUnstoppable}})
				}
				if open && start != nil && outcome != expiryGone {
					u.pending[l] = start
				}
			}
		} else {
			ex.Unstoppable = true
		}
		if !u.st.expired[digest] {
			if err := u.appendExpiry(ex, inventory); err != nil {
				u.failed = err
				u.expiryWriteFailed[digest] = true
				fmt.Fprintf(os.Stderr, "ataniq-launcher: cannot record waiver expiry: %v\n", err)
				continue
			}
		}
		delete(u.waiting, digest)
	}
}

// Small snapshots retain the original single-line format. For larger ones
// commit bounded batches, then seal the snapshot with the remaining entries.
func (u *usesStore) appendExpiry(ex *usesExpired, inventory []inventoryLaunch) error {
	for len(inventory) > expiryBatch {
		if err := u.append(&usesInventory{WaiverSHA256: ex.WaiverSHA256, Launches: inventory[:expiryBatch]}); err != nil {
			return err
		}
		inventory = inventory[expiryBatch:]
	}
	for _, l := range inventory {
		ex.Launches = append(ex.Launches, l.usesOpen)
	}
	return u.append(ex)
}

// A launch takes the least certain outcome of its open names.
type expiryOutcome uint8

const (
	expiryGone        expiryOutcome = iota
	expiryStopping                  // TERM delivered, recorded group not yet proven empty
	expiryUnstoppable               // no safe signal or no reliable observation
)

// stopExpired uses the signed copy that the launcher wrote before sending the
// holder. The two ledgers identify it; a missing copy, changed trust root or
// different invocation never authorizes a signal.
func (u *usesStore) stopExpired(ctx context.Context, s *Server, l *launchInfo, start *usesStart) expiryOutcome {
	if s.store.degraded || s.store.failed != nil || start.Launch != l.launchID || start.Role != l.role ||
		start.Units[1] != l.workload().name || start.BootID != l.bootID {
		return expiryUnstoppable
	}
	tr, err := loadTrust(s.cfg.Root, s.cfg.Layout)
	if err != nil || tr.instances[l.inst16] == nil {
		return expiryUnstoppable
	}
	rc := &reqCtx{ctx: ctx, s: s, cfg: &s.cfg, tr: tr, inst: tr.instances[l.inst16]}
	stem, err := folderStem(l.holder().name)
	if err != nil {
		return expiryUnstoppable
	}
	run, err := relOf(s.cfg.Layout.InstanceRun)
	if err != nil {
		return expiryUnstoppable
	}
	file, err := readTrusted(s.cfg.Root, path.Join(run, l.inst16, holderFolderName, stem, recordFileName))
	if err != nil || !bytes.HasSuffix(file, []byte{'\n'}) {
		return expiryUnstoppable
	}
	line := strings.TrimSuffix(string(file), "\n")
	sum := sha256.Sum256([]byte(line))
	if hex.EncodeToString(sum[:]) != l.recordDigest {
		return expiryUnstoppable
	}
	v, bad := rc.launch(line)
	if bad != nil || v.ActivationDigest != start.WaiverSHA256 || v.TupleDigest != l.tupleDigest ||
		v.HolderUnit != l.holder().name || v.WorkloadUnit != l.workload().name || v.Key.Project != start.Project {
		return expiryUnstoppable
	}
	// Allow the recorded group the same two seconds as the lifecycle after
	// expiry. An overdue launcher need not grant another grace on restart.
	sig := brokerwire.SIGTERM
	if !u.inGrace(start.WaiverSHA256) {
		sig = brokerwire.SIGKILL
	}
	outcome := expiryGone
	for _, n := range []*nameInfo{l.workload(), l.holder()} {
		if n.sent && n.closed == "" {
			outcome = max(outcome, u.stopExpiredName(rc, line, n, sig))
		}
	}
	return outcome
}

func (u *usesStore) stopExpiredName(rc *reqCtx, line string, n *nameInfo, sig string) expiryOutcome {
	// A send without a first observation may still be queued. The normal
	// fence removes its go-file before inspecting and recording or closing it.
	if n.observed == nil {
		if _, bad := rc.fence(line, n.name); bad != nil {
			return expiryUnstoppable
		}
		if n.closed != "" {
			return expiryGone
		}
	}
	o := n.observed
	req := &brokerwire.SignalRequest{Line: line, Name: n.name, Signal: sig, InvocationID: o.invocationID,
		ControlGroup: o.cgroupPath, ControlGroupID: o.cgroupID}
	var bad *Refusal
	if sig != brokerwire.SIGTERM || !u.termSent[o] {
		_, bad = rc.signal(req, brokerwire.DevExpirySignal)
		if bad == nil {
			u.recordStop(n.launch.launchID, req, usesAskedByExpiry)
		} else if bad.Code != brokerwire.CodeNotLoaded && bad.Code != brokerwire.CodeInvocationChanged {
			return expiryUnstoppable
		}
	}
	// Signal delivery is not proof of exit. Leave the consumed observation
	// for the lifecycle to close. A restart before the expired line commits
	// can still reconstruct the snapshot and check the original group.
	st, err := rc.cfg.Units.Inspect(rc.ctx, n.name)
	if err != nil || (st.Loaded && st.InvocationID != o.invocationID) {
		return expiryUnstoppable
	}
	if bad != nil && bad.Code == brokerwire.CodeInvocationChanged {
		// systemd can clear the group after exit. The signal's identity
		// check then refuses even though the same ended invocation is loaded.
		if !st.Loaded || st.MainPID != 0 || st.ControlGroup != "" ||
			(st.Active != leadunit.ActiveInactive && st.Active != leadunit.ActiveFailed) {
			return expiryUnstoppable
		}
	}
	recorded := leadunit.State{Unit: n.name, InvocationID: o.invocationID,
		ControlGroup: o.cgroupPath, ControlGroupID: o.cgroupID}
	empty, err := rc.cfg.Units.Empty(rc.ctx, recorded)
	if err != nil {
		return expiryUnstoppable
	}
	// Empty may prove an old group gone even if a replacement appeared
	// during the proof. Such a unit still needs operator attention.
	st, err = rc.cfg.Units.Inspect(rc.ctx, n.name)
	if err != nil || (st.Loaded && st.InvocationID != o.invocationID) {
		return expiryUnstoppable
	}
	if empty {
		return expiryGone
	}
	if sig == brokerwire.SIGTERM && bad == nil && st.Loaded && st.ControlGroup == o.cgroupPath && st.ControlGroupID == o.cgroupID {
		return expiryStopping
	}
	return expiryUnstoppable
}

// refused appends the refused line of a refusal, once per (op, launch, code).
// It has three silent returns. When the trust root no longer names an instance
// of the caller, the line is lost, and the launcher's journal gets one line
// with the operation and the refusal's code, both fixed words, and nothing
// else: no detail, path, error text, unit or launch. A line that does not
// verify is not a request of this instance, and a repeated refusal is already
// recorded, so those two stay silent. The answer to the daemon never changes.
func (u *usesStore) refused(rc *reqCtx, id *connIdent, op, line string, ref *Refusal) {
	// The holder wait and waiver expiry can both outlast the request's
	// trust snapshot. Verify the audit line against the current instance.
	rc.tr, rc.inst, _ = rc.s.requestTrust(id)
	if rc.inst == nil {
		fmt.Fprintf(rc.s.journal, "ataniq-launcher: waiver-uses: refused line not written: %s %s\n", op, ref.Code)
		return
	}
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

// stopped records an accepted daemon signal. Only the expiry signal frame
// for a launch whose own waiver has expired earns the expiry attribution.
func (u *usesStore) stopped(rc *reqCtx, req *brokerwire.SignalRequest, kind byte) {
	v, bad := rc.verifyStop(req.Line)
	if bad != nil {
		return
	}
	launch := launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}
	caller := usesAskedByDaemon
	if seen := u.st.seen[v.ActivationDigest]; kind == brokerwire.DevExpirySignal && !seen.IsZero() && (u.st.expired[v.ActivationDigest] || u.remaining(v.ActivationDigest, seen) <= 0) {
		caller = usesAskedByExpiry
	}
	u.recordStop(launch, req, caller)
}

func (u *usesStore) recordStop(launch launchRef, req *brokerwire.SignalRequest, caller string) {
	if u.st.stops[usesStopKey{launch, req.Name, req.Signal, caller}] {
		return
	}
	u.append(&usesStop{Launch: launch, Unit: req.Name, Signal: req.Signal, AskedBy: caller})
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
