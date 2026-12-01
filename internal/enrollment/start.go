package enrollment

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/checkpoint"
)

// Store owns the local writer lock and the admitted witness session. Its mu
// is the store lock and its lane the witness-call lane (see latch).
type Store struct {
	mu               latch
	lane             latch
	timer            func(time.Duration) <-chan time.Time
	shut             atomic.Bool
	clock            Clock
	view             *WitnessRead
	fenced           bool
	cfg              *LaunchLog
	launch           *launchState
	files            lockedLedger
	b                Binding
	client           checkpoint.Client
	session          ed25519.PrivateKey
	verifier         assignment.Verifier
	ledger           assignment.Ledger
	lastReceipt      *AdvanceReceipt
	retainedPosition uint64
	state            checkpoint.State
	pending          *pendingAdvance
	restart          *Restart
	resumed          *AdvanceReceipt
	reclaimed        *checkpoint.Receipt
	fault            Fault
	stopped          bool
}

// Ledger returns the last admitted projection, for preparing a signed event.
func (s *Store) Ledger() (assignment.Ledger, error) {
	s.lock()
	defer s.unlock()
	if s.stopped || s.files == nil {
		return assignment.Ledger{}, refuse(Closed, nil)
	}
	return s.ledger, nil
}

func (s *Store) Close() error {
	s.lock()
	defer s.unlock()
	return s.closeLocked()
}

func (s *Store) closeLocked() error {
	s.stopped = true
	s.shut.Store(true)
	if s.files == nil {
		return nil
	}
	err := s.files.close()
	s.files = nil
	clear(s.session)
	if s.cfg != nil {
		clear(s.cfg.HomeKey)
	}
	return errors.Join(err, s.launch.close())
}

func (s *Store) read(ctx context.Context, prior checkpoint.ID) (checkpoint.View, error) {
	if err := s.needLane(); err != nil {
		return checkpoint.View{}, err
	}
	q := checkpoint.ReadRequest{Slot: s.b.Slot, Challenge: id(), ReceiptID: prior}
	v, err := s.client.Read(ctx, q)
	if err == nil {
		err = checkpoint.VerifyView(s.b.WitnessPin, q, v)
	}
	if err != nil {
		return checkpoint.View{}, witnessError(err)
	}
	if err := s.identity(v); err != nil {
		return checkpoint.View{}, err
	}
	return v, nil
}

// identity checks that a view is of this binding's slot and not retired.
func (s *Store) identity(v checkpoint.View) error {
	if v.Current.Slot != s.b.Slot || v.Current.Epoch != s.b.Epoch || v.Current.Header != s.b.Header {
		return refuse(IdentityMismatch, nil)
	}
	if v.Current.Status == checkpoint.Retired {
		return refuse(Retired, nil)
	}
	return nil
}

func compare(head assignment.Checkpoint, state checkpoint.State, retained ...uint64) error {
	switch checkpoint.Compare(head, state, retained...) {
	case checkpoint.Equal:
		return nil
	case checkpoint.HomeAhead:
		return refuse(HomeAhead, nil)
	case checkpoint.HomeBehind:
		return refuse(HomeBehind, nil)
	case checkpoint.Fork:
		return refuse(Fork, nil)
	case checkpoint.Retired:
		return refuse(Retired, nil)
	default:
		return refuse(Unknown, nil)
	}
}

func (s *Store) confirm(ctx context.Context, op string, q checkpoint.Intent, r checkpoint.Receipt) (checkpoint.State, error) {
	body, err := q.Body("")
	if err != nil {
		return checkpoint.State{}, refuse(Unknown, err)
	}
	if err := checkpoint.MatchReceipt(s.b.WitnessPin, s.b.Epoch, op, body, r); err != nil {
		return checkpoint.State{}, refuse(Unknown, err)
	}
	v, err := s.read(ctx, checkpoint.ID{})
	if err != nil {
		return checkpoint.State{}, err
	}
	ack, err := checkpoint.VerifyReceipt(s.b.WitnessPin, r)
	if err != nil {
		return checkpoint.State{}, refuse(Unknown, err)
	}
	if v.Current != ack.State {
		return checkpoint.State{}, refuse(Occupied, checkpoint.ErrStale)
	}
	return v.Current, nil
}

// Start authenticates the ledger and any staged evidence before claiming a
// fresh session. A committed advance can be verified by its historical receipt.
func Start(ctx context.Context, root LedgerStore, b Binding, client checkpoint.Client, session ed25519.PrivateKey, fault Fault) (*Store, error) {
	return start(ctx, root, b, client, session, fault, nil, nil)
}

func start(ctx context.Context, root LedgerStore, b Binding, client checkpoint.Client, session ed25519.PrivateKey, fault Fault, restart *Restart, launch *LaunchLog) (*Store, error) {
	if c := reflect.ValueOf(client); !c.IsValid() || (c.Kind() == reflect.Pointer && c.IsNil()) {
		return nil, refuse(Unreachable, errors.New("missing witness client"))
	}
	if len(session) != ed25519.PrivateKeySize {
		return nil, refuse(Unknown, checkpoint.ErrRefused)
	}
	q, err := b.request()
	if err != nil {
		return nil, refuse(Unknown, err)
	}
	body, err := q.Body("")
	if err != nil {
		return nil, refuse(Unknown, err)
	}
	if err := checkpoint.MatchReceipt(b.WitnessPin, b.Epoch, "enroll", body, b.Receipt); err != nil {
		return nil, refuse(Unknown, err)
	}
	verifier, err := wire.NewVerifier(b.Header, b.HomePin)
	if err != nil {
		return nil, refuse(IdentityMismatch, err)
	}
	f, err := root.lock(fault)
	if err != nil {
		return nil, err
	}
	b.WitnessPin = slices.Clone(b.WitnessPin)
	s := &Store{mu: newLatch(), lane: newLatch(), timer: time.After, files: f, b: b, client: client, session: slices.Clone(session), verifier: verifier, fault: fault, restart: restart, cfg: launch}
	if launch != nil {
		s.clock = launch.Clock
	}
	// The store is not shared yet, so the lane is free. Its calls go through
	// it all the same, and it is free again before anyone else can ask.
	s.lane <- struct{}{}
	err = s.start(ctx, q.HeaderBytes)
	s.leaveLane()
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *Store) start(ctx context.Context, header []byte) error {
	r, identity, err := s.files.readLedger()
	if err != nil {
		return err
	}
	if identity != s.b.Identity {
		return refuse(IdentityMismatch, nil)
	}
	ledger, last, err := replay(r, header, s.verifier)
	if err != nil {
		return err
	}
	stage, err := s.files.stage()
	if err != nil {
		return err
	}
	// The launch log is read, and judged, before the witness is asked for
	// anything. It is written only after the witness comparison below.
	var plan *launchPlan
	if s.cfg != nil {
		if plan, err = s.planLaunchLog(ledger.Checkpoint()); err != nil {
			return err
		}
		if s.restart != nil {
			if s.restart.Launch == (checkpoint.LaunchHead{}) {
				s.restart.Launch = plan.head
			} else if s.restart.Launch != plan.head {
				return refuse(InvalidRestart, errors.New("launch log head is not the log's"))
			}
		}
	}
	v, err := s.read(ctx, s.b.EnrollmentID)
	if err != nil {
		return err
	}
	if v.Prior == nil || checkpoint.ReceiptDigest(*v.Prior) != checkpoint.ReceiptDigest(s.b.Receipt) {
		return refuse(Unknown, errors.New("original enrollment receipt missing or changed"))
	}
	if err := s.files.check(); err != nil {
		return err
	}
	if s.restart != nil {
		// Before any mutation: the witness's signed lease must cover F, and an
		// occupied session must be one the policy lets this process take over.
		// Resuming a stage that no reclaim can follow would only extend the old
		// session's lease.
		info, err := s.leaseInfo(ctx)
		if err != nil {
			return err
		}
		if v.Current.SessionKeyID != "" {
			if !info.AutoReclaim {
				return refuse(PolicyOff, nil)
			}
			if info.SinceAck >= info.Cap {
				return refuse(CapReached, nil)
			}
		}
	}
	var recovered *AdvanceReceipt
	if stage != nil {
		recovered, v, err = s.inspectStage(ctx, stage, last, ledger.Checkpoint(), v)
		if err != nil {
			return err
		}
	}
	if err := compare(ledger.Checkpoint(), v.Current); err != nil {
		return err
	}
	if err := s.loadReceipt(ctx, ledger.Checkpoint(), last, recovered); err != nil {
		return err
	}
	if err := compare(ledger.Checkpoint(), v.Current, s.retainedPosition); err != nil {
		return err
	}
	if err := s.files.check(); err != nil {
		return err
	}
	if plan != nil {
		// After the comparison with the witness, and before its first change.
		if err := s.applyLaunchPlan(plan); err != nil {
			return err
		}
	}
	if s.restart != nil && v.Current.SessionKeyID != "" {
		s.state, err = s.reclaim(ctx, ledger.Checkpoint())
	} else {
		s.state, err = s.claim(ctx, v)
	}
	if err != nil {
		return err
	}
	if err = compare(ledger.Checkpoint(), s.state); err != nil {
		return err
	}
	if err := s.files.check(); err != nil {
		return err
	}
	if recovered != nil {
		if err := s.saveReceipt(*recovered); err != nil {
			return err
		}
	}
	if stage != nil {
		if err := s.files.clearStage(); err != nil {
			return refuse(Interrupted, err)
		}
	}
	if err := s.files.check(); err != nil {
		return err
	}
	s.ledger = ledger
	return nil
}

func equalHeader(raw, expected []byte) error {
	if _, err := assignment.NewLedgerFromHeader(raw); err != nil {
		if _, eventErr := assignment.DecodeRecord(raw); eventErr == nil {
			return refuse(MissingHeader, nil)
		}
		return ledgerError(err)
	}
	if !bytes.Equal(raw, expected) {
		return refuse(IdentityMismatch, nil)
	}
	return nil
}

func ledgerError(err error) error {
	if errors.Is(err, assignment.ErrFormat) {
		return refuse(Legacy, err)
	}
	return refuse(Corrupt, err)
}

// Use the assignment frame bound and retain the LF. An unfinished tail is
// evidence; the managed opener must never trim or complete it.
func readFrame(reader *bufio.Reader) ([]byte, error) {
	raw, err := reader.ReadSlice('\n')
	if errors.Is(err, io.EOF) && len(raw) > 0 {
		return nil, refuse(Truncated, err)
	}
	if err != nil && err != io.EOF {
		return nil, ledgerError(err)
	}
	return raw, err
}

func replay(r io.Reader, hdr []byte, verifier assignment.Verifier) (assignment.Ledger, []byte, error) {
	reader := bufio.NewReaderSize(r, 64<<10)
	raw, err := readFrame(reader)
	if err == io.EOF {
		return assignment.Ledger{}, nil, refuse(MissingHeader, nil)
	}
	if err != nil {
		return assignment.Ledger{}, nil, err
	}
	if err := equalHeader(raw, hdr); err != nil {
		return assignment.Ledger{}, nil, err
	}
	return replayEvents(reader, hdr, verifier)
}

func replayEvents(reader *bufio.Reader, hdr []byte, verifier assignment.Verifier) (assignment.Ledger, []byte, error) {
	var events []assignment.Event
	var last []byte
	for {
		raw, err := readFrame(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			return assignment.Ledger{}, nil, err
		}
		e, err := assignment.DecodeRecord(raw)
		if err != nil {
			return assignment.Ledger{}, nil, ledgerError(err)
		}
		events = append(events, e)
		last = append(last[:0], raw...)
	}
	l, err := assignment.ReplayFromHeader(hdr, events, verifier)
	if err != nil {
		return assignment.Ledger{}, nil, ledgerError(err)
	}
	return l, last, nil
}
