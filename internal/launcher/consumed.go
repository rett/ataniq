package launcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/unitid"
)

// The consumed-name record (N2 3.4) is a file of canonical JSON lines: a
// header, then records that each carry their sequence number, the chain hash
// of the line before and their kind. This file is the pure part: the lines,
// their codec and the replay that rebuilds what the launcher knows of every
// name. Reading, writing, syncing and locking are consumed_linux.go's.

const (
	// headerFormat and recordVersion are the header's words.
	headerFormat  = "ataniq-launcher-consumed"
	recordVersion = 1
	// chainDomain starts the chain hash of every record line.
	chainDomain = "ataniq.launcher.consumed.v1\x00"
)

// The kinds of record.
const (
	kindConsumed  = "consumed"
	kindSend      = "send"
	kindResult    = "result"
	kindObserved  = "observed"
	kindFenced    = "fenced"
	kindGone      = "gone"
	kindNeverSent = "never-sent"
	kindBootEnded = "boot-ended"
	// kindActivation records the highest activation epoch a start accepted and
	// the digest of the record that carried it. It is not about a name: only
	// start-holder appends it, and settle replays it and ignores it.
	kindActivation = "activation"
)

// The outcomes of a start call.
const (
	outcomeOK      = "ok"
	outcomeRefused = "refused"
	outcomeLost    = "lost"
)

// headerLine is line 1 of the file.
type headerLine struct {
	Format     string `json:"format"`
	LauncherID string `json:"launcher_id"`
	Version    int    `json:"version"`
}

// launchRef names a launch: its role epoch and intent.
type launchRef struct {
	Intent    string        `json:"intent"`
	RoleEpoch frame.Counter `json:"role_epoch"`
}

type recBase struct {
	Seq      uint64 `json:"seq"`
	PrevHash string `json:"prev_hash"`
	Kind     string `json:"kind"`
}

func (b *recBase) base() *recBase { return b }

// record is any line of the file after the header.
type record interface {
	base() *recBase
	kind() string
}

// consumedRec consumes both names of a launch. Incarnation, LogID and Parent
// are members N2's table does not list: settle needs the first two and the
// parent check the third.
type consumedRec struct {
	recBase
	BootID       string     `json:"boot_id"`
	Inst16       string     `json:"inst16"`
	Incarnation  string     `json:"incarnation"`
	LogID        string     `json:"log_id"`
	LaunchID     launchRef  `json:"launch_id"`
	Role         string     `json:"role"`
	Parent       *launchRef `json:"parent"`
	TupleDigest  string     `json:"tuple_digest"`
	Names        []string   `json:"names"`
	RecordDigest string     `json:"record_digest"`
}

type sendRec struct {
	recBase
	Name string `json:"name"`
}

type resultRec struct {
	recBase
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
}

type observedRec struct {
	recBase
	Name         string `json:"name"`
	InvocationID string `json:"invocation_id"`
	CgroupPath   string `json:"cgroup_path"`
	CgroupID     string `json:"cgroup_id"`
}

// expiryCheckpoint records the position from which the dev launcher inventories
// a waiver's sent-open names. The prefix remains in the consumed chain even
// if the independent waiver audit fills before the inventory is sealed.
type expiryCheckpoint struct {
	recBase
	WaiverSHA256 string `json:"waiver_sha256"`
}

func (*expiryCheckpoint) kind() string { return "expiry-checkpoint" }

type fencedRec struct {
	recBase
	Name string `json:"name"`
}

type goneRec struct {
	recBase
	Name         string `json:"name"`
	InvocationID string `json:"invocation_id"`
}

type neverSentRec struct {
	recBase
	Name string `json:"name"`
}

type bootEndedRec struct {
	recBase
	Name string `json:"name"`
}

// activationRec is the launcher's highest accepted activation epoch (N6 3.2): the
// epoch of the managed activation record that a start-holder accepted and its
// digest, as internal/activation computes it. Its epoch is strictly higher than
// the one of the activation record before it, so the replayed record can only
// move the epoch up.
type activationRec struct {
	recBase
	Digest string        `json:"activation_digest"`
	Epoch  frame.Counter `json:"activation_epoch"`
}

func (*consumedRec) kind() string   { return kindConsumed }
func (*sendRec) kind() string       { return kindSend }
func (*resultRec) kind() string     { return kindResult }
func (*observedRec) kind() string   { return kindObserved }
func (*fencedRec) kind() string     { return kindFenced }
func (*goneRec) kind() string       { return kindGone }
func (*neverSentRec) kind() string  { return kindNeverSent }
func (*bootEndedRec) kind() string  { return kindBootEnded }
func (*activationRec) kind() string { return kindActivation }

// newRecord returns an empty record of the kind.
func newRecord(kind string) record {
	switch kind {
	case kindConsumed:
		return &consumedRec{}
	case kindSend:
		return &sendRec{}
	case kindResult:
		return &resultRec{}
	case kindObserved:
		return &observedRec{}
	case kindFenced:
		return &fencedRec{}
	case kindGone:
		return &goneRec{}
	case kindNeverSent:
		return &neverSentRec{}
	case kindBootEnded:
		return &bootEndedRec{}
	case kindActivation:
		return &activationRec{}
	case "expiry-checkpoint":
		if hostlayout.Mode == "devlaunch" {
			return &expiryCheckpoint{}
		}
	}
	return nil
}

// chainHash is the chain hash of a record line without its LF.
func chainHash(line []byte) string {
	h := sha256.New()
	h.Write([]byte(chainDomain))
	h.Write(line)
	return hex.EncodeToString(h.Sum(nil))
}

// headerHash is the hash a first record's prev_hash names: the SHA-256 of the
// header line without its LF.
func headerHash(line []byte) string {
	s := sha256.Sum256(line)
	return hex.EncodeToString(s[:])
}

// encodeLine returns the canonical bytes of v and one LF.
func encodeLine(v any) ([]byte, error) {
	b, err := frame.Marshal(v, maxConsumedLine)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// decodeRecord reads one record line (without its LF) strictly: canonical
// bytes, no unknown or missing member, a kind of the table.
func decodeRecord(line []byte) (record, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(line, &members); err != nil {
		return nil, errors.New("the line is not a JSON object")
	}
	var kind string
	if raw, ok := members["kind"]; !ok || json.Unmarshal(raw, &kind) != nil {
		return nil, errors.New("the line has no kind")
	}
	r := newRecord(kind)
	if r == nil {
		return nil, errors.New("the line has an unknown kind")
	}
	if err := frame.Unmarshal(line, r, maxConsumedLine); err != nil {
		return nil, errors.New("the line is not the canonical form of a " + kind + " record")
	}
	return r, nil
}

// obs is the first observation of a name's unit.
type obs struct {
	invocationID string
	cgroupPath   string
	cgroupID     string
}

// nameInfo is everything the record says of one unit name.
type nameInfo struct {
	name               string
	purpose            unitid.Purpose
	launch             *launchInfo
	sentSeq, closedSeq uint64 // consumed chain positions, zero until the event
	sent               bool
	result             string // "", ok, refused or lost
	observed           *obs
	closed             string // "" while open, else the stage that closed it
}

// launchInfo is one consumed launch.
type launchInfo struct {
	bootID       string
	inst16       string
	incarnation  string
	logID        string
	launchID     launchRef
	role         string
	parent       *launchRef
	tupleDigest  string
	recordDigest string
	names        [2]*nameInfo // holder, workload
}

func (l *launchInfo) holder() *nameInfo   { return l.names[0] }
func (l *launchInfo) workload() *nameInfo { return l.names[1] }

// stage names are those of brokerwire's closing stages.
const (
	stageRefused   = "refused"
	stageNeverSent = "never-sent"
	stageFenced    = "fenced"
	stageGone      = "gone"
	stageBootEnded = "boot-ended"
)

// consumedState is the replayed record: the head, every launch in the order
// it was consumed and every name.
type consumedState struct {
	checkpoints map[string]uint64 // waiver digest to consumed chain position
	launcherID  string
	headSeq     uint64
	headHash    string
	// prevHash is the prev_hash of the newest record: the chain hash before the
	// head, or "" while the file holds only its header.
	prevHash string
	launches []*launchInfo
	names    map[string]*nameInfo
	// seenEpoch and seenDigest are the last activation record's: the highest
	// activation epoch a start accepted and the digest that carried it. Zero
	// and "" while the file holds none.
	seenEpoch  uint64
	seenDigest string
}

func newState(header []byte) (*consumedState, error) {
	var h headerLine
	if err := frame.Unmarshal(header, &h, maxConsumedLine); err != nil {
		return nil, errors.New("the header is not canonical")
	}
	if h.Format != headerFormat || h.Version != recordVersion || !isLowerHex(h.LauncherID, 32) {
		return nil, errors.New("the header is not a launcher consumed-record header")
	}
	return &consumedState{launcherID: h.LauncherID, headHash: headerHash(header), names: map[string]*nameInfo{}}, nil
}

func validBootID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f'):
			return false
		}
	}
	return true
}

func validLaunchRef(l launchRef) bool {
	return isLowerHex(l.Intent, 32) && l.RoleEpoch >= 1
}

// accept checks a record against the state without changing it: the sequence
// number and chain hash, then the rules of its kind. It returns the function
// that applies the record. line is the record's line without its LF.
func (s *consumedState) accept(r record, line []byte) (commit func(), err error) {
	b := r.base()
	if b.Seq != s.headSeq+1 {
		return nil, fmt.Errorf("seq %d follows %d", b.Seq, s.headSeq)
	}
	if b.PrevHash != s.headHash {
		return nil, errors.New("prev_hash is not the chain hash of the line before")
	}
	apply, err := s.acceptKind(r)
	if err != nil {
		return nil, err
	}
	hash := chainHash(line)
	return func() {
		apply()
		s.headSeq = b.Seq
		s.prevHash = b.PrevHash
		s.headHash = hash
	}, nil
}

func (s *consumedState) acceptKind(r record) (func(), error) {
	switch r := r.(type) {
	case *consumedRec:
		return s.acceptConsumed(r)
	case *sendRec:
		n, err := s.open(r.Name)
		if err != nil {
			return nil, err
		}
		if n.sent {
			return nil, errors.New("the name was sent already")
		}
		return func() { n.sent, n.sentSeq = true, r.Seq }, nil
	case *resultRec:
		n, err := s.open(r.Name)
		if err != nil {
			return nil, err
		}
		if !n.sent || n.result != "" {
			return nil, errors.New("a result needs a send and comes once")
		}
		switch r.Outcome {
		case outcomeOK, outcomeLost:
			return func() { n.result = r.Outcome }, nil
		case outcomeRefused:
			return func() { n.result, n.closed, n.closedSeq = r.Outcome, stageRefused, r.Seq }, nil
		}
		return nil, errors.New("the outcome is not ok, refused or lost")
	case *observedRec:
		n, err := s.open(r.Name)
		if err != nil {
			return nil, err
		}
		if !n.sent || n.observed != nil {
			return nil, errors.New("an observation needs a send and is written once")
		}
		if !isLowerHex(r.InvocationID, 32) || !strings.HasPrefix(r.CgroupPath, "/") || r.CgroupID == "" {
			return nil, errors.New("the observation names no invocation or control group")
		}
		return func() { n.observed = &obs{r.InvocationID, r.CgroupPath, r.CgroupID} }, nil
	case *fencedRec:
		return s.close(r.Name, stageFenced, func(n *nameInfo) error { return nil })
	case *goneRec:
		return s.close(r.Name, stageGone, func(n *nameInfo) error {
			if n.observed == nil || n.observed.invocationID != r.InvocationID {
				return errors.New("gone names an invocation that was not observed")
			}
			return nil
		})
	case *neverSentRec:
		return s.close(r.Name, stageNeverSent, func(n *nameInfo) error {
			if n.sent {
				return errors.New("a name that was sent is not never-sent")
			}
			return nil
		})
	case *bootEndedRec:
		return s.close(r.Name, stageBootEnded, func(n *nameInfo) error { return nil })
	case *activationRec:
		return s.acceptActivation(r)
	case *expiryCheckpoint:
		if hostlayout.Mode != "devlaunch" || !isLowerHex(r.WaiverSHA256, 64) || s.checkpoints[r.WaiverSHA256] != 0 {
			return nil, errors.New("invalid or duplicate expiry checkpoint")
		}
		return func() {
			if s.checkpoints == nil {
				s.checkpoints = make(map[string]uint64)
			}
			s.checkpoints[r.WaiverSHA256] = r.Seq
		}, nil
	}
	return nil, errors.New("not a record")
}

// acceptActivation checks an activation record: a digest of 64 hex digits and an
// epoch of at least 1 that is strictly higher than the one before.
func (s *consumedState) acceptActivation(r *activationRec) (func(), error) {
	switch {
	case !isLowerHex(r.Digest, 64):
		return nil, errors.New("activation_digest is not 64 hex digits")
	case r.Epoch < 1:
		return nil, errors.New("activation_epoch is not at least 1")
	case uint64(r.Epoch) <= s.seenEpoch:
		return nil, errors.New("activation_epoch is not higher than the one before")
	}
	return func() { s.seenEpoch, s.seenDigest = uint64(r.Epoch), r.Digest }, nil
}

// open returns the name, which must be known and open.
func (s *consumedState) open(name string) (*nameInfo, error) {
	n := s.names[name]
	if n == nil {
		return nil, errors.New("the name was not consumed")
	}
	if n.closed != "" {
		return nil, errors.New("the name is closed")
	}
	return n, nil
}

func (s *consumedState) close(name, stage string, check func(*nameInfo) error) (func(), error) {
	n, err := s.open(name)
	if err != nil {
		return nil, err
	}
	if err := check(n); err != nil {
		return nil, err
	}
	return func() { n.closed, n.closedSeq = stage, s.headSeq+1 }, nil
}

func (s *consumedState) acceptConsumed(r *consumedRec) (func(), error) {
	kind, err := unitid.ClassifyRole(r.Role)
	if err != nil || kind == unitid.RoleSupervisor {
		return nil, errors.New("the role is not a lead or a coordinator")
	}
	switch {
	case !validBootID(r.BootID):
		return nil, errors.New("boot_id is not a boot identity")
	case !isLowerHex(r.Inst16, 16) || !isLowerHex(r.Incarnation, 32) || !isLowerHex(r.LogID, 32):
		return nil, errors.New("inst16, incarnation or log_id is not lower-case hex")
	case !validLaunchRef(r.LaunchID):
		return nil, errors.New("launch_id is not a launch")
	case (r.Parent != nil) != (kind == unitid.RoleCoordinator) || (r.Parent != nil && !validLaunchRef(*r.Parent)):
		return nil, errors.New("parent is present if and only if the role is a coordinator's")
	case !isLowerHex(r.TupleDigest, 64) || !isLowerHex(r.RecordDigest, 64):
		return nil, errors.New("tuple_digest or record_digest is not 64 hex digits")
	case len(r.Names) != 2:
		return nil, errors.New("names are not a holder and a workload")
	}
	var stems [2]string
	for i, want := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
		stem, p, err := unitid.ParseName(r.Names[i])
		if err != nil || p != want {
			return nil, errors.New("a name is not the unit name of its purpose")
		}
		stems[i] = stem
		if s.names[r.Names[i]] != nil {
			return nil, errors.New("a name was consumed already")
		}
	}
	if stems[0] != stems[1] {
		return nil, errors.New("the two names are of two launches")
	}
	return func() {
		l := &launchInfo{bootID: r.BootID, inst16: r.Inst16, incarnation: r.Incarnation, logID: r.LogID,
			launchID: r.LaunchID, role: r.Role, parent: r.Parent, tupleDigest: r.TupleDigest, recordDigest: r.RecordDigest}
		for i, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
			n := &nameInfo{name: r.Names[i], purpose: p, launch: l}
			l.names[i] = n
			s.names[n.name] = n
		}
		s.launches = append(s.launches, l)
	}, nil
}

// replay rebuilds the state of a file whose last line has its LF: the header,
// then every record. The error names the first line that fails and never shows
// its content.
func replay(file []byte) (*consumedState, error) {
	if len(file) == 0 || file[len(file)-1] != '\n' {
		return nil, errors.New("the file does not end in an LF")
	}
	ls := bytes.Split(file[:len(file)-1], []byte{'\n'})
	st, err := newState(ls[0])
	if err != nil {
		return nil, err
	}
	for i, line := range ls[1:] {
		if len(line) > maxConsumedLine {
			return nil, fmt.Errorf("line %d is over %d bytes", i+2, maxConsumedLine)
		}
		r, err := decodeRecord(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+2, err)
		}
		commit, err := st.accept(r, line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+2, err)
		}
		commit()
	}
	return st, nil
}

// newestLaunch returns the newest consumed launch of the role of the instance,
// or nil.
func (s *consumedState) newestLaunch(inst16, role string) *launchInfo {
	for i := len(s.launches) - 1; i >= 0; i-- {
		if l := s.launches[i]; l.inst16 == inst16 && l.role == role {
			return l
		}
	}
	return nil
}

// lastConsumedBoot returns the boot of the newest consumed record, or "".
func (s *consumedState) lastConsumedBoot() string {
	if len(s.launches) == 0 {
		return ""
	}
	return s.launches[len(s.launches)-1].bootID
}

// openNames returns every open name in the order it was consumed.
func (s *consumedState) openNames() []*nameInfo {
	var out []*nameInfo
	for _, l := range s.launches {
		for _, n := range l.names {
			if n.closed == "" {
				out = append(out, n)
			}
		}
	}
	return out
}
