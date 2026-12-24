package main

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/wire"
)

// The desk's view of a lead whose output stopped inside a control sequence: the
// holder's still picture is shown, nothing follows it, and the view goes on or
// ends with the lead. The desk has no code of its own for this.
func TestDeskStillPicture(t *testing.T) {
	exe := staticTestRenderer(t)
	// open opens a view of a lead that hangs in a title string, and waits for
	// its picture.
	open := func(t *testing.T) (*holderRig, *View) {
		t.Helper()
		r := newHolderRig(t, exe, func(c *serve.Config) {
			// The notice of the wait comes before the picture, never after it.
			c.SnapshotNotice, c.SnapshotStill = 50*time.Millisecond, 200*time.Millisecond
		})
		r.print("\x1b[2J\x1b[3;5HHUNG HERE\x1b]2;half a ti")
		v, _ := r.open()
		r.shows(v, "HUNG HERE")
		return r, v
	}

	t.Run("stands and goes on", func(t *testing.T) {
		r, v := open(t)
		time.Sleep(10 * holderCheck) // a wrong check would come by now
		// The desk may still read the last frames of the picture when the clock
		// moves the first time.
		r.until("the view to be quiet", func() bool {
			r.clock.advance(quietAfter)
			return v.quiet(r.clock.now())
		})
		if r.received(wire.TypeSnapshot) != 1 || r.received(wire.TypeOutput) != 0 || r.received(wire.TypeCheck) != 0 {
			t.Fatal("the picture is not one snapshot alone")
		}
		r.shows(v, "HUNG HERE") // and the view still runs

		r.print("tle\a\x1b[5;5HIT GOES ON")
		r.shows(v, "IT GOES ON")
		var order []byte
		for _, f := range r.frames() {
			n, err := wire.DecodeNotice(f.Payload)
			if f.Type == wire.TypeSnapshot || f.Type == wire.TypeNotice && err == nil && n.Reason == wire.ReasonResync {
				order = append(order, f.Type)
			}
		}
		if want := []byte{wire.TypeSnapshot, wire.TypeNotice, wire.TypeSnapshot}; !bytes.Equal(order, want) {
			t.Fatalf("the snapshots and resync notices came as %q, want %q", order, want)
		}

		start := r.position()
		r.print("\x1b[7;5HAND ON")
		r.shows(v, "AND ON")
		if !slices.ContainsFunc(r.frames(), func(f wire.Frame) bool { return f.Type == wire.TypeOutput && framePosition(f) == start }) ||
			r.received(wire.TypeSnapshot) != 2 {
			t.Fatal("the later output was not followed from the second snapshot")
		}
	})

	t.Run("the lead exits", func(t *testing.T) {
		r, v := open(t)
		r.run("exit 3")
		waitClosed(t, v.Done(), "the end of the view")
		if v.State() != StateLeadEnded || v.Grid() != nil {
			t.Fatalf("after the exit: %q, picture %v", v.State(), v.Grid() != nil)
		}
		if n := r.received(wire.TypeSnapshot); n != 1 {
			t.Fatalf("%d snapshots, want the still picture alone", n)
		}
	})
}
