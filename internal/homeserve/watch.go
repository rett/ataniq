package homeserve

import (
	"context"

	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// watcher is one open watch. Its channel holds one change at most; a newer
// change takes the place of one not yet read, so a slow watcher never blocks
// another or the bind path.
type watcher struct {
	ch chan homegate.Change
	// after is the request's after pair, the caller's filter. It is never
	// sent: the caller may name sequences the home never held.
	after homegate.Change
	// sent is the pair last sent, zero before the first. Each of its members
	// is a sequence the home read from its own ledger and launch log.
	sent homegate.Change
}

// Watch opens a watch after the request's ledger and launch sequences. The
// channel carries the pair the home holds whenever either member is above
// the request's and the pair moved since it was last sent. It is closed when
// ctx ends, on Close and when the home is fenced.
func (b *Backend) Watch(ctx context.Context, s homegate.Session, req homegate.WatchRequest) (<-chan homegate.Change, error) {
	if b.isFenced() {
		return nil, refusedFenced()
	}
	w := &watcher{ch: make(chan homegate.Change, 1), after: homegate.Change{Ledger: req.AfterLedger, Launch: req.AfterLaunch}}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, refusal(homegate.CodeHomeClosed, "the home is shutting down", true, 0)
	}
	b.watchers[w] = struct{}{}
	b.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
		case <-b.done:
		case <-b.fenced:
		}
		b.drop(w)
	}()
	// A watch opened behind the current pair hears of it at once.
	b.Changed()
	return w.ch, nil
}

// Changed wakes the watches whose ledger or launch sequence moved. The backend
// calls it after each bind it served and each refresh; the command calls it
// after an owner's advance of the ledger. It reads both sequences in one
// snapshot of the store, so each pair it sends is one the home held at one
// instant (N1 section 2.5); both only grow, so the larger of two such pairs is
// the later one.
func (b *Backend) Changed() {
	l, h, err := b.cfg.Store.Heads()
	if err != nil {
		return
	}
	cur := homegate.Change{Ledger: frame.Counter(l.Sequence), Launch: frame.Counter(h.Sequence)}
	b.mu.Lock()
	defer b.mu.Unlock()
	for w := range b.watchers {
		// Never send a pair below one already sent, whatever the order of two
		// wakes: each member is the highest the home read, never the caller's.
		next := homegate.Change{Ledger: max(cur.Ledger, w.sent.Ledger), Launch: max(cur.Launch, w.sent.Launch)}
		if next == w.sent || (next.Ledger <= w.after.Ledger && next.Launch <= w.after.Launch) {
			continue
		}
		w.sent = next
		select {
		case <-w.ch:
		default:
		}
		// The send cannot block: the channel was emptied above and every send
		// holds b.mu.
		w.ch <- w.sent
	}
}

// drop ends one watch.
func (b *Backend) drop(w *watcher) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.watchers[w]; ok {
		delete(b.watchers, w)
		close(w.ch)
	}
}

// closeWatchers ends every watch, for good.
func (b *Backend) closeWatchers() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for w := range b.watchers {
		delete(b.watchers, w)
		close(w.ch)
	}
}
