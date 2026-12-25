package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
)

// followStepSink is a made-up renderer: it records every call and refuses the
// operations it is told to.
type followStepSink struct {
	calls                             []string
	failRestore, failFeed, failResize bool
}

var followStepRefused = errors.New("the sink refuses")

func (s *followStepSink) restore(b []byte) error {
	s.calls = append(s.calls, fmt.Sprintf("restore %d", len(b)))
	if s.failRestore {
		return followStepRefused
	}
	return nil
}

func (s *followStepSink) Feed(b []byte) error {
	s.calls = append(s.calls, fmt.Sprintf("feed %q", b))
	if s.failFeed {
		return followStepRefused
	}
	return nil
}

func (s *followStepSink) Resize(rows, cols int) error {
	s.calls = append(s.calls, fmt.Sprintf("resize %dx%d", rows, cols))
	if s.failResize {
		return followStepRefused
	}
	return nil
}

func (s *followStepSink) invalidate() { s.calls = append(s.calls, "invalidate") }

// stepTestScreen stands for a lead's snapshot. The step never reads it.
var stepTestScreen = []byte("SCREEN")

// stepTestRestored is the sink's record of a restore of stepTestScreen.
var stepTestRestored = fmt.Sprintf("restore %d", len(stepTestScreen))

// stepTestRaw is a frame of that type with that payload, as it came.
func stepTestRaw(typ byte, payload []byte) wire.Frame {
	return wire.Frame{Type: typ, Payload: payload}
}

// stepTestSnapshotPayload is the payload of a snapshot of n bytes at pos,
// built by hand: the 8-byte position, then the bytes.
func stepTestSnapshotPayload(pos uint64, n int) []byte {
	b := make([]byte, 8+n)
	binary.BigEndian.PutUint64(b, pos)
	return b
}

// stepTestCase is a frame sequence and what the step did after its last frame.
type stepTestCase struct {
	name   string
	frames []wire.Frame
	result stepResult
	calls  []string // every call of the sink, over the whole sequence
	after  frameStep
}

// stepTestCases has one case for each rule of the stream.
func stepTestCases(t *testing.T) []stepTestCase {
	h := holderFrames{t: t}
	snap := h.snapshot(5, stepTestScreen)
	resync := h.notice(wire.ReasonResync)
	welcome, err := wire.EncodeWelcome(wire.Welcome{
		Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: "lead",
		Epoch: 1, Runtime: "test", Caps: wire.DefaultCaps(),
	})
	if err != nil {
		t.Fatal(err)
	}
	const last = uint64(math.MaxUint64)
	limit := h.snapshot(0, make([]byte, deskgrid.SnapshotLimit))
	r := stepTestRestored
	live5 := frameStep{position: 5, live: true}
	return []stepTestCase{
		// Snapshots.
		{"first snapshot", []wire.Frame{snap}, stepTaken, []string{r}, live5},
		{"snapshot while live", []wire.Frame{snap, h.snapshot(5, stepTestScreen)}, stepBroken, []string{r}, live5},
		{"snapshot below the position", []wire.Frame{snap, h.output(5, "abc"), resync, h.snapshot(7, stepTestScreen)},
			stepBroken, []string{r, `feed "abc"`, "invalidate"}, frameStep{position: 8}},
		{"snapshot at the position after a resync", []wire.Frame{snap, h.output(5, "abc"), resync, h.snapshot(8, stepTestScreen)},
			stepTaken, []string{r, `feed "abc"`, "invalidate", r}, frameStep{position: 8, live: true}},
		{"snapshot past the position after a resync", []wire.Frame{snap, resync, h.snapshot(9, stepTestScreen)},
			stepTaken, []string{r, "invalidate", r}, frameStep{position: 9, live: true}},
		// The step's own check of an empty screen.
		{"empty snapshot", []wire.Frame{stepTestRaw(wire.TypeSnapshot, stepTestSnapshotPayload(5, 0))}, stepBroken, nil, frameStep{}},
		// wire.MaxSnapshotData equals deskgrid.SnapshotLimit, so today this
		// proves the decoder's limit: wire.DecodeSnapshot refuses the frame
		// before the step's own upper bound. That bound is defence in depth for
		// the day the two numbers differ.
		{"snapshot one byte over the limit", []wire.Frame{stepTestRaw(wire.TypeSnapshot, stepTestSnapshotPayload(5, deskgrid.SnapshotLimit+1))},
			stepBroken, nil, frameStep{}},
		{"snapshot of exactly the limit", []wire.Frame{limit}, stepTaken,
			[]string{fmt.Sprintf("restore %d", deskgrid.SnapshotLimit)}, frameStep{live: true}},
		{"snapshot that does not decode", []wire.Frame{stepTestRaw(wire.TypeSnapshot, []byte{0, 0, 0})}, stepBroken, nil, frameStep{}},

		// Output.
		{"output before a snapshot", []wire.Frame{h.output(0, "abc")}, stepBroken, nil, frameStep{}},
		{"output at the position", []wire.Frame{snap, h.output(5, "abc")}, stepTaken, []string{r, `feed "abc"`}, frameStep{position: 8, live: true}},
		{"output below the position", []wire.Frame{snap, h.output(4, "abc")}, stepBroken, []string{r}, live5},
		{"output past the position", []wire.Frame{snap, h.output(6, "abc")}, stepBroken, []string{r}, live5},
		{"output to the last position", []wire.Frame{h.snapshot(last-3, stepTestScreen), h.output(last-3, "abc"), h.output(last, "")},
			stepTaken, []string{r, `feed "abc"`, `feed ""`}, frameStep{position: last, live: true}},
		{"output whose length would overflow the position", []wire.Frame{h.snapshot(last-2, stepTestScreen), h.output(last-2, "abc")},
			stepBroken, []string{r}, frameStep{position: last - 2, live: true}},
		{"output past the last position", []wire.Frame{h.snapshot(last, stepTestScreen), h.output(last, "x")},
			stepBroken, []string{r}, frameStep{position: last, live: true}},
		// Feed sends nothing for empty data.
		{"empty output", []wire.Frame{snap, h.output(5, "")}, stepTaken, []string{r, `feed ""`}, live5},
		{"output that does not decode", []wire.Frame{snap, stepTestRaw(wire.TypeOutput, []byte{0, 0, 0})}, stepBroken, []string{r}, live5},

		// Notices.
		{"too-slow notice", []wire.Frame{h.notice(wire.ReasonTooSlow)}, stepTaken, nil, frameStep{dropped: true}},
		{"stalled notice", []wire.Frame{h.notice(wire.ReasonStalled)}, stepTaken, nil, frameStep{dropped: true}},
		{"too-slow notice while live", []wire.Frame{snap, h.notice(wire.ReasonTooSlow)}, stepTaken, []string{r}, frameStep{position: 5, live: true, dropped: true}},
		{"notice with another reason", []wire.Frame{snap, h.notice(wire.ReasonWriterChanged)}, stepTaken, []string{r}, live5},
		{"resync while not live", []wire.Frame{resync}, stepBroken, nil, frameStep{}},
		{"resync while live", []wire.Frame{snap, resync}, stepResync, []string{r, "invalidate"}, frameStep{position: 5}},
		{"output after a resync", []wire.Frame{snap, resync, h.output(5, "abc")}, stepBroken, []string{r, "invalidate"}, frameStep{position: 5}},
		{"second resync", []wire.Frame{snap, resync, resync}, stepBroken, []string{r, "invalidate"}, frameStep{position: 5}},
		{"notice that does not decode", []wire.Frame{stepTestRaw(wire.TypeNotice, []byte("{"))}, stepBroken, nil, frameStep{}},

		// Sizes.
		{"size before a snapshot", []wire.Frame{h.size(80, 24)}, stepBroken, nil, frameStep{}},
		{"size inside the bounds", []wire.Frame{snap, h.size(80, 24)}, stepTaken, []string{r, "resize 24x80"}, live5},
		{"size of the least bounds", []wire.Frame{snap, h.size(snapshotcodec.MinCols, snapshotcodec.MinRows)}, stepTaken,
			[]string{r, fmt.Sprintf("resize %dx%d", snapshotcodec.MinRows, snapshotcodec.MinCols)}, live5},
		{"size of the largest bounds", []wire.Frame{snap, h.size(snapshotcodec.MaxCols, snapshotcodec.MaxRows)}, stepTaken,
			[]string{r, fmt.Sprintf("resize %dx%d", snapshotcodec.MaxRows, snapshotcodec.MaxCols)}, live5},
		// snapshotcodec.MinRows is the wire's least dimension, so today the
		// decoder refuses this one.
		{"size of rows below the bounds", []wire.Frame{snap, stepTestRaw(wire.TypeSize, []byte(fmt.Sprintf(`{"columns":80,"rows":%d}`, snapshotcodec.MinRows-1)))},
			stepBroken, []string{r}, live5},
		{"size of rows above the bounds", []wire.Frame{snap, h.size(80, snapshotcodec.MaxRows+1)}, stepBroken, []string{r}, live5},
		{"size of columns below the bounds", []wire.Frame{snap, h.size(snapshotcodec.MinCols-1, 24)}, stepBroken, []string{r}, live5},
		{"size of columns above the bounds", []wire.Frame{snap, h.size(snapshotcodec.MaxCols+1, 24)}, stepBroken, []string{r}, live5},
		{"size that does not decode", []wire.Frame{snap, stepTestRaw(wire.TypeSize, []byte("{"))}, stepBroken, []string{r}, live5},

		// Checks.
		{"check at the position", []wire.Frame{snap, h.check(5)}, stepTaken, []string{r}, live5},
		{"check at another position", []wire.Frame{snap, h.check(6)}, stepBroken, []string{r}, live5},
		{"check before a snapshot", []wire.Frame{h.check(0)}, stepBroken, nil, frameStep{}},
		{"check that does not decode", []wire.Frame{snap, stepTestRaw(wire.TypeCheck, []byte("{"))}, stepBroken, []string{r}, live5},

		// Roles.
		{"viewer role", []wire.Frame{h.role(wire.RoleViewer)}, stepTaken, nil, frameStep{}},
		{"writer role", []wire.Frame{snap, h.role(wire.RoleWriter)}, stepBroken, []string{r}, live5},
		{"role that does not decode", []wire.Frame{stepTestRaw(wire.TypeRole, []byte("{"))}, stepBroken, nil, frameStep{}},

		// The rest. Nothing of an exit, a modes or a state frame is read.
		{"exit", []wire.Frame{snap, h.exit()}, stepExit, []string{r}, live5},
		{"exit before a snapshot", []wire.Frame{h.exit()}, stepExit, nil, frameStep{}},
		{"exit that does not decode", []wire.Frame{stepTestRaw(wire.TypeExit, []byte("{"))}, stepExit, nil, frameStep{}},
		{"welcome", []wire.Frame{snap, stepTestRaw(wire.TypeWelcome, welcome)}, stepBroken, []string{r}, live5},
		{"welcome that does not decode", []wire.Frame{stepTestRaw(wire.TypeWelcome, []byte("{"))}, stepBroken, nil, frameStep{}},
		{"modes", []wire.Frame{snap, h.modes()}, stepTaken, []string{r}, live5},
		{"state", []wire.Frame{snap, h.state()}, stepTaken, []string{r}, live5},
		{"modes before a snapshot", []wire.Frame{h.modes()}, stepTaken, nil, frameStep{}},
		{"state before a snapshot", []wire.Frame{h.state()}, stepTaken, nil, frameStep{}},
		{"modes that does not decode", []wire.Frame{stepTestRaw(wire.TypeModes, []byte("{"))}, stepTaken, nil, frameStep{}},
		{"state that does not decode", []wire.Frame{stepTestRaw(wire.TypeState, []byte("{"))}, stepTaken, nil, frameStep{}},
	}
}

// stepTestRun applies the frames to a new step. Each frame before the last
// must be taken or start a resync. It returns the step, the result of the
// last frame and the number of the sink's calls before it.
func stepTestRun(t *testing.T, sink *followStepSink, frames []wire.Frame) (frameStep, stepResult, int) {
	t.Helper()
	var s frameStep
	for i, f := range frames[:len(frames)-1] {
		if got := s.apply(sink, f); got != stepTaken && got != stepResync {
			t.Fatalf("frame %d (%s) gave %d", i, wire.TypeName(f.Type), got)
		}
	}
	before := len(sink.calls)
	// The call comes first: an expression list does not order it against the
	// read of s.
	got := s.apply(sink, frames[len(frames)-1])
	return s, got, before
}

// The step holds every rule by which the live view takes the holder's frames.
func TestFollowStep(t *testing.T) {
	for _, tc := range stepTestCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			sink := &followStepSink{}
			s, got, _ := stepTestRun(t, sink, tc.frames)
			if got != tc.result {
				t.Errorf("result %d, want %d", got, tc.result)
			}
			if !slices.Equal(sink.calls, tc.calls) {
				t.Errorf("the sink was called %q, want %q", sink.calls, tc.calls)
			}
			if s != tc.after {
				t.Errorf("the step is %+v, want %+v", s, tc.after)
			}
		})
	}
}

// A refusal of the sink is never taken for a frame that breaks a rule, and a
// frame that breaks a rule never reaches the sink, so a reader of the result
// can tell a dead renderer from a damaged stream.
func TestFollowStepSinkRefusal(t *testing.T) {
	h := holderFrames{t: t}
	snap := h.snapshot(5, stepTestScreen)
	for _, tc := range []struct {
		name   string
		sink   followStepSink
		frames []wire.Frame
		call   string
	}{
		{"restore", followStepSink{failRestore: true}, []wire.Frame{h.notice(wire.ReasonTooSlow), snap}, stepTestRestored},
		{"restore after a resync", followStepSink{}, []wire.Frame{snap, h.output(5, "abc"), h.notice(wire.ReasonResync), h.snapshot(9, stepTestScreen)}, stepTestRestored},
		{"feed", followStepSink{}, []wire.Frame{snap, h.output(5, "abc"), h.output(8, "def")}, `feed "def"`},
		{"feed of empty output", followStepSink{}, []wire.Frame{snap, h.output(5, "")}, `feed ""`},
		{"resize", followStepSink{}, []wire.Frame{snap, h.size(80, 24)}, "resize 24x80"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &tc.sink
			var s frameStep
			for i, f := range tc.frames[:len(tc.frames)-1] {
				if got := s.apply(sink, f); got != stepTaken && got != stepResync {
					t.Fatalf("frame %d gave %d", i, got)
				}
			}
			// Every operation is refused from the last frame on.
			sink.failRestore, sink.failFeed, sink.failResize = true, true, true
			was, before := s, len(sink.calls)
			if got := s.apply(sink, tc.frames[len(tc.frames)-1]); got != stepSinkFailed {
				t.Errorf("result %d, want stepSinkFailed (%d)", got, stepSinkFailed)
			}
			if s != was {
				t.Errorf("the step moved from %+v to %+v", was, s)
			}
			if calls := sink.calls[before:]; !slices.Equal(calls, []string{tc.call}) {
				t.Errorf("the sink was called %q, want %q", calls, tc.call)
			}
		})
	}

	broken := 0
	for _, tc := range stepTestCases(t) {
		if tc.result != stepBroken {
			continue
		}
		broken++
		t.Run("broken/"+tc.name, func(t *testing.T) {
			sink := &followStepSink{}
			s, got, before := stepTestRun(t, sink, tc.frames)
			if got != stepBroken {
				t.Fatalf("result %d, want stepBroken", got)
			}
			if calls := sink.calls[before:]; len(calls) != 0 {
				t.Errorf("the sink was called %q for a broken frame", calls)
			}
			// A sink that refuses everything does not change the verdict.
			refusing := &followStepSink{}
			var r frameStep
			for _, f := range tc.frames[:len(tc.frames)-1] {
				r.apply(refusing, f)
			}
			refusing.failRestore, refusing.failFeed, refusing.failResize = true, true, true
			was := r
			if got := r.apply(refusing, tc.frames[len(tc.frames)-1]); got != stepBroken {
				t.Errorf("with a refusing sink the result is %d, want stepBroken", got)
			}
			if r != was || r != s {
				t.Errorf("the step moved from %+v to %+v", was, r)
			}
		})
	}
	if broken < 20 {
		t.Fatalf("only %d broken cases", broken)
	}
}
