//go:build linux && (ataniq_canary || ataniq_devlaunch)

package injectbridge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ataniq/internal/inject"
	"ataniq/internal/leadholder/wire"
)

// DeliverTimeout is how long after the call a delivery may last: the fence's
// deadline. It bounds the whole attempt, the wait for the input lock
// included, because Deliver ends its context at that deadline. It is shorter
// than the control server's own bound on a delivery, so the result is given
// before the server stops waiting.
const DeliverTimeout = 10 * time.Second

// headerStart is how the first line of a message starts, before its id.
const headerStart = "[ataniq-msg id="

// Deliverer delivers messages to the session of one Bridge. Its Deliver is the
// method the control server asks of a deliverer. The session's input lock
// serialises deliveries.
//
// One made by NewDeliverer keeps no state between calls and asks the fence for
// no removal. One made by NewRemovingDeliverer remembers what it pasted last.
type Deliverer struct {
	b    *Bridge
	mode string
	// own is what a removing deliverer remembers, nil for one that asks for no
	// removal.
	own *memory
	// fence takes the place of inject.Deliver in a test of this package.
	fence func(context.Context, inject.Session, inject.Message, inject.Options) inject.Result
}

// NewDeliverer returns the deliverer of b. expectedMode is the permission mode
// the agent's footer must show for a delivery to be made, on a runtime whose
// screen shows one; it goes to the fence as it is.
func NewDeliverer(b *Bridge, expectedMode string) *Deliverer {
	return &Deliverer{b: b, mode: expectedMode}
}

// NewRemovingDeliverer returns a deliverer of b, as NewDeliverer does, that
// also asks the fence to take the deliverer's own earlier text out of the
// composer before it pastes (inject.Options.Removal). For that it remembers,
// for the session of b, what each call of the fence says it must
// (inject.Result.Pasted): at first nothing, and later the text of its last
// paste. Each new value takes the place of the one before, whatever the outcome
// was, also when the control server no longer waits for the result. A call that
// ends before the fence changes nothing.
//
// The fence writes a removal key only for a version that has one in the tested
// table, and none has one today. What changes until then is one answer: a
// composer that holds text gives not-now, composer, nothing.
//
// The text is the message of an operator. It is held in memory only, in the
// Deliverer, and goes when that goes. No result, detail or error holds it, and
// printing the Deliverer with package fmt does not show it.
func NewRemovingDeliverer(b *Bridge, expectedMode string) *Deliverer {
	d := NewDeliverer(b, expectedMode)
	d.own = &memory{turn: make(chan struct{}, 1), last: new(inject.Removal)}
	return d
}

// Format prints whether the deliverer removes its own earlier text, for every
// verb, and never that text.
func (d Deliverer) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "injectbridge.Deliverer{removing: %t}", d.own != nil)
}

// memory is what a removing deliverer remembers between two calls. Whoever has
// the turn may read and change last. A call keeps the turn from before the
// fence until it has stored what the fence said, so two calls at once could
// not each start from the same text and one of them lose the other's.
type memory struct {
	turn chan struct{} // holds one value while a call has the turn
	last *inject.Removal
}

// take waits for the turn, and says false when ctx ended first.
func (m *memory) take(ctx context.Context) bool {
	select {
	case m.turn <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *memory) release() { <-m.turn }

// Deliver runs the library's fence once for one message and returns its
// result in the wire's words (see WireResult). It never retries, and it
// writes nothing itself.
//
// The first line of text is the message's header. It must start with
// "[ataniq-msg id=", the message id and a space, and the id must be one the
// wire accepts; otherwise the result is that of a refused text (refused, text,
// nothing) and neither the library nor the session is touched.
//
// The whole call, the wait for the input lock included, ends within
// DeliverTimeout, or at ctx's deadline when that is earlier; nothing is
// written later. When ctx has ended before the fence writes,
// the result is not-now, not-ready, nothing; an error of the session
// (session.ErrClosed, session.ErrInputBroken, a failed write) is uncertain,
// died, with what was written before it. A removing deliverer
// (NewRemovingDeliverer) may have written removal keys before any of these: the
// result's Keys counts them, and its Written speaks of this message only.
func (d *Deliverer) Deliver(ctx context.Context, messageID, text string) wire.InjectResult {
	if ctx == nil {
		ctx = context.Background()
	}
	header, _, _ := strings.Cut(text, "\n")
	if wire.CheckMessageID(messageID) != nil || !strings.HasPrefix(header, headerStart+messageID+" ") {
		return WireResult(inject.Result{
			Written: inject.WrittenNothing, Outcome: inject.OutcomeRefusedText,
			Detail: "the first line of the text is not the header of the message id",
		})
	}
	// A nil *Bridge in the interface would not be nil to the library.
	var s inject.Session
	if b := d.bridge(); b != nil {
		s = b
	}
	opts := d.options(ctx)
	// The wait for the input lock is bounded by ctx alone: end ctx at the
	// fence's deadline too, so that the result comes before the server's bound.
	ctx, cancel := context.WithDeadline(ctx, opts.Deadline)
	defer cancel()
	return WireResult(d.run(ctx, s, inject.Message{Text: text, Header: header}, opts))
}

// run calls the fence once. For a removing deliverer it gives the fence what
// the deliverer remembers, and remembers what the fence then says.
func (d *Deliverer) run(ctx context.Context, s inject.Session, msg inject.Message, opts inject.Options) inject.Result {
	fence := inject.Deliver
	if d != nil && d.fence != nil {
		fence = d.fence
	}
	// Without the turn ctx has ended, and the fence says so for itself: it is
	// asked for no removal and does not touch the session.
	if d == nil || d.own == nil || !d.own.take(ctx) {
		return fence(ctx, s, msg, opts)
	}
	defer d.own.release()
	opts.Removal = d.own.last
	res := fence(ctx, s, msg, opts)
	pasted := res.Pasted
	d.own.last = &pasted
	return res
}

// now returns the configured clock, or time.Now.
func (b *Bridge) now() func() time.Time {
	if b == nil || b.cfg.Now == nil {
		return time.Now
	}
	return b.cfg.Now
}

func (d *Deliverer) bridge() *Bridge {
	if d == nil {
		return nil
	}
	return d.b
}

// options are the fence's settings for a delivery that starts now: the
// deadline DeliverTimeout from now on the bridge's clock, or ctx's deadline
// when that is earlier, the expected mode and the clock. The Removal is nil:
// run sets it for a removing deliverer.
func (d *Deliverer) options(ctx context.Context) inject.Options {
	now := d.bridge().now()
	deadline := now().Add(DeliverTimeout)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	opts := inject.Options{Deadline: deadline, Now: now}
	if d != nil {
		opts.ExpectedMode = d.mode
	}
	return opts
}
