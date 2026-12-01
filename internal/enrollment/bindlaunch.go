package enrollment

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
)

// Limits of LaunchesSince: the page bound of the home's service.
const (
	minLaunchPage = 1
	maxLaunchPage = 64
)

// LaunchRequest is a bind-launch request: its ID, 32 lower-case hex digits and
// equal to the body's top-level request_id, and the body as it arrived, with or
// without seq.
type LaunchRequest struct {
	ID   string
	Body []byte
}

// LaunchReader is the replayed launch log as the issuing code may read it. It
// has no way to add a record, and it is good for the one call of the IssueFunc
// that receives it.
type LaunchReader interface {
	// Latest returns the latest launch of a role of a row.
	Latest(key assignment.Key, role string) (launchrec.Record, bool)
	// Head returns the log's head.
	Head() checkpoint.LaunchHead
}

// IssueView is what the issuing code sees under the store lock: the admitted
// ledger, the installed witness view and the launch log.
type IssueView struct {
	Ledger   assignment.Ledger
	Witness  WitnessRead
	Launches LaunchReader
}

// IssueFunc is the home service's side of a launch: it checks the conditions of
// a launch against the view and returns a draft record, or refuses, and its
// refusal is BindLaunch's, unchanged. It runs under the store lock, so the
// ledger and the log cannot move under it, and it must not call the witness or
// the store. The draft fills only key, head, public_digest, holder, role,
// parent, decision, profile_digest, boot_id, supersedes and activation_digest;
// the store fills the rest, and a draft that sets another member is refused.
type IssueFunc func(IssueView) (launchrec.Record, error)

type launchView struct{ l *launchrec.Log }

func (v *launchView) Latest(key assignment.Key, role string) (launchrec.Record, bool) {
	return v.l.Latest(key, role)
}

func (v *launchView) Head() checkpoint.LaunchHead { return logHead(v.l) }

func invalid(err error) error { return refuse(InvalidLaunch, err) }

// ownedMembers names the members of a draft the store fills itself and that the
// draft therefore leaves unset.
func ownedMembers(r launchrec.Record) []string {
	var set []string
	add := func(name string, isSet bool) {
		if isSet {
			set = append(set, name)
		}
	}
	add("schema", r.Schema != 0)
	add("sequence", r.Sequence != 0)
	add("previous_hash", r.PreviousHash != "")
	add("log_id", r.LogID != "")
	add("ledger", r.Ledger != launchrec.LedgerRef{})
	add("role_epoch", r.RoleEpoch != 0)
	add("launch_intent", r.LaunchIntent != "")
	add("unit", r.Unit != launchrec.Unit{})
	add("issued_boottime_ns", r.IssuedBoottimeNS != 0)
	add("not_after_boottime_ns", r.NotAfterBoottimeNS != 0)
	add("session", r.Session != launchrec.Session{})
	add("witness_view", r.WitnessView != launchrec.WitnessView{})
	add("request_id", r.RequestID != "")
	add("request_digest", r.RequestDigest != "")
	add("signature", r.Signature != "")
	return set
}

// checkRequest checks the request's form and returns its digest.
func checkRequest(req LaunchRequest) (string, error) {
	if !lowerHexN(req.ID, 32) {
		return "", invalid(errors.New("request ID is not 32 lower-case hex digits"))
	}
	digest, err := launchrec.RequestDigest(req.Body)
	if err != nil {
		return "", invalid(err)
	}
	var body struct {
		RequestID *string `json:"request_id"`
	}
	if json.Unmarshal(req.Body, &body) != nil || body.RequestID == nil || *body.RequestID != req.ID {
		return "", invalid(errors.New("request_id of the body is not the request ID"))
	}
	return digest, nil
}

// launchReady is nil when the store can issue: it has a launch log, it is open,
// not fenced, not stopped, and the log's in-memory copy is the durable one.
func (s *Store) launchReady() error {
	switch {
	case s.files == nil:
		return refuse(Closed, nil)
	case s.launch == nil:
		return refuse(Unknown, errors.New("no launch log"))
	case s.fenced:
		return refuse(WitnessFenced, nil)
	case s.stopped || s.launch.broken:
		return refuse(Closed, nil)
	}
	return nil
}

// BindLaunch is the only path that writes a launch record. In this order it
// answers a known request ID from the log, byte for byte, whatever has changed
// since (and refuses the same ID with another request); refuses without a
// witness view; asks issue, under the store lock, for the draft; fills the
// members of the record that are the store's, from the ledger, the view, the log
// and the clock; seals it with the home key; adds it to the log; and writes it
// and the head file, each synced. It returns the sealed line only after both
// syncs, so a reply is never ahead of what a restart finds.
//
// It waits at most lockWait for the store lock and answers Busy after that,
// having called nothing and written nothing. A refused draft or request writes
// nothing and leaves the store as it was. An error after the record is
// sealed, a fault included, stops the store: it issues nothing more until it is
// closed and started again, where the torn rule or the one-behind repair of the
// head file applies. A named log that is not the pinned file stops it with
// IdentityMismatch and writes nothing.
func (s *Store) BindLaunch(ctx context.Context, req LaunchRequest, issue IssueFunc) ([]byte, error) {
	if err := s.lockTimed(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if err := s.launchReady(); err != nil {
		return nil, err
	}
	digest, err := checkRequest(req)
	if err != nil {
		return nil, err
	}
	l := s.launch.log
	if known, line, ok := l.Lookup(req.ID); ok {
		if known.RequestDigest != digest {
			return nil, refuse(RequestConflict, nil)
		}
		return line, nil
	}
	if s.view == nil {
		return nil, refuse(WitnessStale, errors.New("no witness view is installed"))
	}
	draft, err := issue(IssueView{Ledger: s.ledger, Witness: s.view.clone(), Launches: &launchView{l}})
	if err != nil {
		return nil, err
	}
	if set := ownedMembers(draft); len(set) > 0 {
		return nil, invalid(fmt.Errorf("the draft sets members the store fills: %v", set))
	}
	r, err := s.fill(draft, l, req.ID, digest)
	if err != nil {
		return nil, err
	}
	line, err := launchrec.Seal(s.cfg.HomeKey, r)
	if err != nil {
		return nil, invalid(err)
	}
	if err := l.Append(line, s.ledger.Checkpoint()); err != nil {
		return nil, invalid(err)
	}
	// The log in memory now holds a record that is not yet durable. Until it
	// is, the store answers nothing from the log and issues nothing.
	s.launch.broken = true
	done := false
	defer func() {
		if !done {
			s.stopped = true
		}
	}()
	if err := after(s.fault, "launch.sealed"); err != nil {
		return nil, refuse(Interrupted, err)
	}
	if err := s.writeLaunch(line, logHead(l)); err != nil {
		return nil, err
	}
	s.launch.latest[latestKey{r.Key, r.Role}] = r.Sequence
	s.launch.broken, done = false, true
	return bytes.Clone(line), nil
}

// fill adds the members of the record that are the store's to a draft.
func (s *Store) fill(r launchrec.Record, l *launchrec.Log, requestID, digest string) (launchrec.Record, error) {
	seq, chain := l.Head()
	r.Schema, r.Sequence, r.PreviousHash, r.LogID = launchrec.Schema, seq+1, chain, l.Header().LogID
	at := s.ledger.Checkpoint()
	r.Ledger = launchrec.LedgerRef{Digest: at.Digest, LedgerID: at.LedgerID, Sequence: at.Sequence}
	epoch, err := l.NextEpoch(r.Key, r.Role)
	if errors.Is(err, launchrec.ErrEpochExhausted) {
		return r, refuse(EpochExhausted, err)
	}
	if err != nil {
		return r, invalid(err)
	}
	r.RoleEpoch = epoch
	var intent [16]byte
	if _, err := rand.Read(intent[:]); err != nil {
		return r, refuse(Interrupted, err)
	}
	r.LaunchIntent = hex.EncodeToString(intent[:])
	if r.Unit, err = launchrec.DeriveUnit(r); err != nil {
		return r, invalid(err)
	}
	r.IssuedBoottimeNS = s.boottime()
	r.NotAfterBoottimeNS = r.IssuedBoottimeNS + launchrec.StartWindowNS
	r.Session = launchrec.Session{SessionKeyID: s.state.SessionKeyID, Fence: s.state.Fence, WitnessRevision: s.view.View.Current.Revision}
	r.WitnessView = launchrec.WitnessView{
		FreshReceiptDigest: s.view.FreshReceiptDigest, SentBoottimeNS: s.view.SentBoottimeNS, SentRealtimeNS: s.view.SentRealtimeNS,
	}
	r.RequestID, r.RequestDigest = requestID, digest
	return r, nil
}

// LookupLaunch returns the stored line of the record of a request ID, byte for
// byte, and the log's head. found is false for an unknown ID. It needs no
// witness view and answers from a stopped store: the records are signed by the
// home, and the reply to a retry after a lost reply is what they say. It waits
// for the store lock as BindLaunch does.
func (s *Store) LookupLaunch(ctx context.Context, requestID string) (line []byte, head checkpoint.LaunchHead, found bool, err error) {
	if err := s.lockTimed(ctx); err != nil {
		return nil, head, false, err
	}
	defer s.unlock()
	if err := s.launchOpen(); err != nil {
		return nil, head, false, err
	}
	_, line, found = s.launch.log.Lookup(requestID)
	return line, s.launchHead(), found, nil
}

// LaunchesSince returns the stored lines of the records after sequence seq, at
// most limit of them (1 to 64), and the log's head.
func (s *Store) LaunchesSince(ctx context.Context, seq uint64, limit int) ([][]byte, checkpoint.LaunchHead, error) {
	if limit < minLaunchPage || limit > maxLaunchPage {
		return nil, checkpoint.LaunchHead{}, invalid(fmt.Errorf("limit %d is outside %d to %d", limit, minLaunchPage, maxLaunchPage))
	}
	if err := s.lockTimed(ctx); err != nil {
		return nil, checkpoint.LaunchHead{}, err
	}
	defer s.unlock()
	if err := s.launchOpen(); err != nil {
		return nil, checkpoint.LaunchHead{}, err
	}
	return s.launch.log.Since(seq, limit), s.launchHead(), nil
}

// LatestLaunches returns the stored line of the latest launch of each role of
// each row, in log order, and the log's head.
func (s *Store) LatestLaunches(ctx context.Context) ([][]byte, checkpoint.LaunchHead, error) {
	if err := s.lockTimed(ctx); err != nil {
		return nil, checkpoint.LaunchHead{}, err
	}
	defer s.unlock()
	if err := s.launchOpen(); err != nil {
		return nil, checkpoint.LaunchHead{}, err
	}
	seqs := make([]uint64, 0, len(s.launch.latest))
	for _, seq := range s.launch.latest {
		seqs = append(seqs, seq)
	}
	slices.Sort(seqs)
	lines := make([][]byte, 0, len(seqs))
	for _, seq := range seqs {
		lines = append(lines, s.launch.log.Since(seq-1, 1)[0])
	}
	return lines, s.launchHead(), nil
}
