package viewdrain

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
)

var errSink = errors.New("sink failed")

// trace is one ordered record of what the fakes were asked.
type trace struct {
	mu     sync.Mutex
	events []string
}

func (tr *trace) add(s string) {
	tr.mu.Lock()
	tr.events = append(tr.events, s)
	tr.mu.Unlock()
}

func (tr *trace) list() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.events...)
}

func (tr *trace) index(s string) int {
	for i, e := range tr.list() {
		if e == s {
			return i
		}
	}
	return -1
}

func (tr *trace) count(prefix string) int {
	n := 0
	for _, e := range tr.list() {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

// recSink keeps the records it made durable and can fail at its Nth append.
type recSink struct {
	tr     *trace
	mu     sync.Mutex
	failAt int // 1-based; 0 never
	calls  int
	recs   []Record
}

func (s *recSink) Append(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.failAt != 0 && s.calls == s.failAt {
		return errSink
	}
	if s.tr != nil {
		s.tr.add("append:" + string(r.Kind))
	}
	s.recs = append(s.recs, r)
	return nil
}

func (s *recSink) records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.recs...)
}

func (s *recSink) kinds() []Kind {
	var out []Kind
	for _, r := range s.records() {
		out = append(out, r.Kind)
	}
	return out
}

// drainFn is a Drainer made of a function.
type drainFn func(ctx context.Context, rev Revocation, t Target) (Receipt, error)

func (f drainFn) Drain(ctx context.Context, rev Revocation, t Target) (Receipt, error) {
	return f(ctx, rev, t)
}

// answering is a drainer that answers every target with a matching receipt.
func answering(tr *trace) drainFn {
	return func(_ context.Context, rev Revocation, t Target) (Receipt, error) {
		if tr != nil {
			tr.add("drain:" + t.Incarnation)
		}
		return receiptFor(rev, t), nil
	}
}

func stopper(tr *trace, err error) StopLocal {
	return func(context.Context, Revocation) error {
		if tr != nil {
			tr.add("stop")
		}
		return err
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
