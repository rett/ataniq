package enrollment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
)

// The names of the launch log's files. The log and the torn copies live in the
// state root beside the ledger, the head file and its temporary beside the
// installation binding. No host path is fixed here: the two directories are
// arguments.
const (
	launchLogName    = "launches.v1.jsonl"
	launchTornPrefix = "launches.v1.torn-"
	launchHeadName   = "launches.head"
	launchHeadTmp    = "launches.head.tmp"

	// maxLaunchHead is the longest head file. The line is 32 + 1 + 20 + 1 + 64
	// bytes at most, and its LF.
	maxLaunchHead = 256
	// maxLaunchLog bounds what the store reads of the log at start.
	maxLaunchLog = 1 << 30
)

// LaunchLog says where the launch log's head file lives, which key signs its
// records and which clock stamps them. Pass it to StartWithLaunchLog.
type LaunchLog struct {
	// BindingDir is the installation binding directory: absolute, clean,
	// outside the state root, and a real directory under trusted ancestors.
	// The head file lives in it, outside the state root's restore domain.
	BindingDir string
	// HomeKey is the home's private key. Its public key must be the
	// binding's pin. The store keeps a copy and zeroes it when it closes.
	HomeKey ed25519.PrivateKey
	// Clock stamps the records and the witness views. Nil means the kernel's
	// CLOCK_BOOTTIME and CLOCK_REALTIME.
	Clock Clock
}

// headerFor is the header of the launch log that serves a ledger.
func headerFor(h assignment.Header, logID string) launchrec.Header {
	return launchrec.Header{
		Authority: h.Authority, Format: launchrec.Format, Incarnation: h.Incarnation,
		KeyID: h.KeyID, LedgerID: h.LedgerID, LogID: logID, Schema: launchrec.Schema, Store: h.Store,
	}
}

// validate checks what can be checked before the root is locked.
func (l LaunchLog) validate(b Binding) error {
	dir := l.BindingDir
	if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) || dir == "/" {
		return refuse(Insecure, errors.New("the binding directory must be absolute and clean"))
	}
	if err := outsideRoot(dir, b.RootPath); err != nil {
		return err
	}
	if len(l.HomeKey) != ed25519.PrivateKeySize || !l.HomeKey.Public().(ed25519.PublicKey).Equal(b.HomePin) {
		return refuse(IdentityMismatch, errors.New("the home key is not the binding's pin"))
	}
	if _, err := launchrec.EncodeHeader(headerFor(b.Header, strings.Repeat("0", 32))); err != nil {
		return refuse(IdentityMismatch, fmt.Errorf("the ledger header cannot head a launch log: %w", err))
	}
	// Open the directory once, as the start will, so that an unprotected one is
	// refused before the root is locked.
	d, err := documentParent(filepath.Join(dir, launchHeadName))
	if err != nil {
		return err
	}
	return d.close()
}

// StartWithLaunchLog is Start, or StartRestart when restart is not nil, for a
// home that keeps a launch log. Under the root's lock, after the ledger and the
// witness have been compared and before the session is claimed, it opens the
// launch log beside the ledger (it creates the log on the first start), moves
// a torn tail aside, replays the log and compares it with the head file of the
// binding directory. Any refusal comes before the witness is asked to change
// anything, and a refusal that is the owner's leaves both files as they were.
// restart.Launch is the log's head: zero means it, and any other value is
// refused with InvalidRestart.
//
// BindLaunch is the only writer of the log, LaunchHead, LookupLaunch,
// LaunchesSince and LatestLaunches read it, and WitnessView installs the view a
// launch is issued on. The store checks none of the conditions of a launch
// (the activation record, the row, the freshness of the view): it fills the
// members that are its own, signs, and writes.
func StartWithLaunchLog(ctx context.Context, root LedgerStore, b Binding, client checkpoint.Client, session ed25519.PrivateKey, fault Fault, restart *Restart, l LaunchLog) (*Store, error) {
	var r *Restart
	if restart != nil {
		c := *restart
		if err := c.validateFor(true); err != nil {
			return nil, err
		}
		r = &c
	}
	if err := l.validate(b); err != nil {
		return nil, err
	}
	l.HomeKey = slices.Clone(l.HomeKey)
	return start(ctx, root, b, client, session, fault, r, &l)
}

// The head file is one line: the log's ID, the sequence of its last record
// and that record's chain hash, or the header hash at sequence 0.

func formatLaunchHead(h checkpoint.LaunchHead) []byte {
	return []byte(h.LogID + " " + strconv.FormatUint(h.Sequence, 10) + " " + h.ChainHash + "\n")
}

func lowerHexN(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// parseLaunchHead accepts exactly what formatLaunchHead writes.
func parseLaunchHead(raw []byte) (checkpoint.LaunchHead, bool) {
	var h checkpoint.LaunchHead
	line, ok := bytes.CutSuffix(raw, []byte("\n"))
	if !ok || len(raw) > maxLaunchHead {
		return h, false
	}
	fields := strings.Split(string(line), " ")
	if len(fields) != 3 || !lowerHexN(fields[0], 32) || !lowerHexN(fields[2], 64) {
		return h, false
	}
	n, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != fields[1] {
		return h, false
	}
	return checkpoint.LaunchHead{LogID: fields[0], Sequence: n, ChainHash: fields[2]}, true
}

// headRule applies the table of N1 section 1.2 to a log at sequence n, whose
// last record has chain hash chain and whose predecessor has before, and a
// head file naming head. It returns whether the head file is one behind and
// must be rewritten.
func headRule(n uint64, chain, before string, head checkpoint.LaunchHead) (repair bool, err error) {
	switch {
	case head.Sequence > n:
		return false, refuse(LaunchLogBehind, errors.New("the head file names a later record than the log holds"))
	case head.Sequence == n:
		if head.ChainHash != chain {
			return false, refuse(LaunchLogFork, errors.New("the head file and the log differ at the head"))
		}
		return false, nil
	case head.Sequence+1 == n:
		if head.ChainHash != before {
			return false, refuse(LaunchLogFork, errors.New("the head file and the log differ one record back"))
		}
		return true, nil
	default:
		return false, refuse(LaunchLogAhead, errors.New("the log holds records the head file does not name"))
	}
}

// LaunchHead returns the head of the launch log: its ID, the sequence of its
// last record and that record's chain hash.
func (s *Store) LaunchHead() (checkpoint.LaunchHead, error) {
	s.lock()
	defer s.unlock()
	if err := s.launchOpen(); err != nil {
		return checkpoint.LaunchHead{}, err
	}
	return s.launchHead(), nil
}

// Heads returns the checkpoint of the admitted ledger and the head of the
// launch log, both read under one hold of the store lock: a pair the store
// held at one instant, never a ledger read before an advance with a launch
// head read after it. It refuses as Ledger and LaunchHead do.
func (s *Store) Heads() (assignment.Checkpoint, checkpoint.LaunchHead, error) {
	s.lock()
	defer s.unlock()
	if s.stopped || s.files == nil {
		return assignment.Checkpoint{}, checkpoint.LaunchHead{}, refuse(Closed, nil)
	}
	if err := s.launchOpen(); err != nil {
		return assignment.Checkpoint{}, checkpoint.LaunchHead{}, err
	}
	return s.ledger.Checkpoint(), s.launchHead(), nil
}

// launchOpen is nil for a store that has a launch log and can answer from it.
func (s *Store) launchOpen() error {
	switch {
	case s.files == nil:
		return refuse(Closed, nil)
	case s.launch == nil:
		return refuse(Unknown, errors.New("no launch log"))
	case s.launch.broken:
		// A record was added in memory and its write is not known to be
		// durable: nothing of the log may be shown until a restart replays it.
		return refuse(Closed, errors.New("the launch log write was not completed"))
	}
	return nil
}

func (s *Store) launchHead() checkpoint.LaunchHead {
	seq, chain := s.launch.log.Head()
	return checkpoint.LaunchHead{LogID: s.launch.log.Header().LogID, Sequence: seq, ChainHash: chain}
}

// logHead is the launch head of a replayed log.
func logHead(l *launchrec.Log) checkpoint.LaunchHead {
	seq, chain := l.Head()
	return checkpoint.LaunchHead{LogID: l.Header().LogID, Sequence: seq, ChainHash: chain}
}

// wrapReplay is the refusal of a log that does not replay.
func wrapReplay(err error) error { return refuse(LaunchLogCorrupt, err) }

// replayLog replays the complete lines of the launch log against the ledger.
func (s *Store) replayLog(complete []byte, at assignment.Checkpoint) (*launchrec.Log, error) {
	l, err := launchrec.Replay(complete, s.b.HomePin, s.b.Header, at)
	if err != nil {
		return nil, wrapReplay(err)
	}
	return l, nil
}
