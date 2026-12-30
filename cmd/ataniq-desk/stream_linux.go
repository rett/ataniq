package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"os"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
	"ataniq/internal/viewwire"
)

// How long a stream may take. A view that has its screen and waits for the next
// frame has no limit here. A healthy holder sends a check about every five
// seconds, even for a quiet lead, so a long silence shows as a quiet view (see
// quietAfter) and does not end the stream.
const (
	// openTimeout is for the open frame, its answer and the greeting together.
	openTimeout = 5 * time.Second
	// snapshotTimeout is for a whole snapshot, from the greeting or from the
	// notice of a resync. Nothing that comes before the snapshot extends it.
	snapshotTimeout = 30 * time.Second
	// frameTimeout is for the rest of a frame or end line that has started.
	frameTimeout = 30 * time.Second
)

// A child stream has one authenticated open frame. After that point this
// function only reads it. Only the selected renderer receives terminal bytes.
func openOutput(ctx context.Context, c deskRPC, dial func() (net.Conn, error), row clientapi.DirectoryRow, views *Views, rows, cols int) (*View, func(), error) {
	if row.Launch == nil || row.LeadRole == "" || row.Target != row.DirectoryTarget.ID() {
		return nil, nil, errors.New("view needs a selected launch")
	}
	launch := *row.Launch
	params, err := viewwire.OpenParams(launch)
	if err != nil {
		return nil, nil, err
	}
	if err := views.checkCap(row.Target); err != nil {
		return nil, nil, err
	}
	var raw json.RawMessage
	if err := c.Call(ctx, row.Target, viewwire.OpViewOpen, params, &raw); err != nil {
		return nil, nil, err
	}
	token, err := viewwire.DecodeOpenResult(raw)
	if err != nil {
		return nil, nil, err
	}
	line, err := viewwire.EncodeOpen("view", token)
	if err != nil {
		return nil, nil, err
	}
	conn, err := dial()
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(openTimeout)); err != nil {
		conn.Close()
		return nil, nil, err
	}
	if _, err = conn.Write(append(line, '\n')); err != nil {
		conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReaderSize(conn, 64<<10)
	rd := viewwire.NewReader(br)
	if err = rd.OpenAnswer("view"); err != nil {
		conn.Close()
		return nil, nil, err
	}
	f, err := rd.Next()
	if err != nil || f.Type != wire.TypeWelcome {
		conn.Close()
		return nil, nil, errors.New("view refused")
	}
	w, err := wire.DecodeWelcome(f.Payload)
	if err != nil || w.Version != wire.ProtocolVersion || w.Role != wire.RoleViewer || w.Epoch != launch.Epoch || w.Lead != row.LeadRole {
		conn.Close()
		return nil, nil, errors.New("view identity changed")
	}
	if err := conn.SetReadDeadline(time.Now().Add(views.snapshotTimeout)); err != nil {
		conn.Close()
		return nil, nil, err
	}
	v, err := views.open(row.Target, rows, cols, false)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	// The renderer's answer to its first size is not the holder's screen.
	v.invalidate()
	followed, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(followed)
		v.end(follow(conn, br, rd, v, views))
	}()
	// The end of the renderer closes the connection, whatever ended it. It also
	// wakes a read from a holder that sends nothing.
	go func() {
		defer close(done)
		<-v.Done()
		conn.Close()
		<-followed
	}()
	// The view ends before its connection, so that a detach is not taken for a
	// connection that was lost.
	return v, func() { v.Close(); <-done }, nil
}

// follow gives the view the holder's frames until the stream ends, and returns
// the state the view then ends with. A view that ended before that, because its
// renderer failed or it was closed, keeps its own state.
//
// The caller has set the deadline of the first snapshot. After that an error to
// set a deadline is not looked at: it means that the connection is closed, which
// the next read says after what is still buffered.
func follow(conn net.Conn, br *bufio.Reader, rd *viewwire.Reader, v *View, views *Views) string {
	var step frameStep
	for {
		if step.live {
			// The next frame may be in the buffer already, whole or in part.
			// Otherwise wait for its first byte for as long as it takes.
			conn.SetReadDeadline(time.Time{})
			if _, err := br.Peek(1); err != nil {
				return endState(err, step.dropped)
			}
			conn.SetReadDeadline(time.Now().Add(views.frameTimeout))
		}
		frame, err := rd.Next()
		if err != nil {
			return endState(err, step.dropped)
		}
		v.hear(views.now())
		switch step.apply(v, frame) {
		case stepResync:
			conn.SetReadDeadline(time.Now().Add(views.snapshotTimeout))
		case stepExit:
			return StateLeadEnded
		case stepBroken, stepSinkFailed:
			return StateLost
		}
	}
}

// stepSink is what the frame step drives: the renderer of a live view or of a
// recording.
type stepSink interface {
	restore(snapshot []byte) error
	Feed(output []byte) error
	Resize(rows, cols int) error
	invalidate()
}

var _ stepSink = (*View)(nil)

// stepResult is what one frame did to the step and its sink.
type stepResult int

const (
	stepTaken      stepResult = iota // applied, or a frame that needs nothing
	stepResync                       // a resync notice: the sink was invalidated, a snapshot must follow
	stepExit                         // the holder's exit frame
	stepBroken                       // the frame breaks a rule of the stream
	stepSinkFailed                   // the sink refused an operation
)

// frameStep holds the rules by which the holder's frames reach a sink. Every
// check of a frame is made before the sink is called, so an error of the sink
// is never taken for a frame that breaks a rule. A frame that is refused, by
// the rules or by the sink, changes nothing of the step.
type frameStep struct {
	// position is where the next output starts.
	position uint64
	// live is false while a snapshot is due: at the start and after a resync.
	live bool
	// dropped is whether the holder said that it dropped this desk, for
	// reading too slowly or not at all. Only the reason of that notice is kept.
	dropped bool
}

// apply takes one frame of the holder's stream.
func (s *frameStep) apply(sink stepSink, f wire.Frame) stepResult {
	switch f.Type {
	case wire.TypeSnapshot:
		// The bytes are a lead's: only the renderer decodes them. Their size
		// is checked here with the bounds of View.restore.
		pos, screen, err := wire.DecodeSnapshot(f.Payload)
		if err != nil || s.live || pos < s.position || len(screen) == 0 || len(screen) > deskgrid.SnapshotLimit {
			return stepBroken
		}
		if sink.restore(screen) != nil {
			return stepSinkFailed
		}
		s.position, s.live = pos, true
	case wire.TypeOutput:
		pos, data, err := wire.DecodeOutput(f.Payload)
		if err != nil || !s.live || pos != s.position || uint64(len(data)) > math.MaxUint64-pos {
			return stepBroken
		}
		if sink.Feed(data) != nil {
			return stepSinkFailed
		}
		s.position += uint64(len(data))
	case wire.TypeNotice:
		notice, err := wire.DecodeNotice(f.Payload)
		if err != nil {
			return stepBroken
		}
		if notice.Reason == wire.ReasonTooSlow || notice.Reason == wire.ReasonStalled {
			s.dropped = true
		}
		if notice.Reason != wire.ReasonResync {
			return stepTaken
		}
		if !s.live {
			return stepBroken
		}
		s.live = false
		sink.invalidate()
		return stepResync
	case wire.TypeSize:
		size, err := wire.DecodeSize(f.Payload)
		if err != nil || !s.live ||
			size.Rows < snapshotcodec.MinRows || size.Rows > snapshotcodec.MaxRows ||
			size.Columns < snapshotcodec.MinCols || size.Columns > snapshotcodec.MaxCols {
			return stepBroken
		}
		if sink.Resize(size.Rows, size.Columns) != nil {
			return stepSinkFailed
		}
	case wire.TypeCheck:
		// Only the position is compared. The digest is over the holder's
		// whole terminal state, which the broker does not have.
		check, err := wire.DecodeCheck(f.Payload)
		if err != nil || !s.live || check.Position != s.position {
			return stepBroken
		}
	case wire.TypeRole:
		// A viewer cannot take a writer role.
		role, err := wire.DecodeRole(f.Payload)
		if err != nil || role.Role != wire.RoleViewer {
			return stepBroken
		}
	case wire.TypeExit:
		// The frame alone says it. Nothing in it is read, kept or shown.
		return stepExit
	case wire.TypeWelcome:
		return stepBroken
	}
	return stepTaken
}

// endState is the state of a view whose stream could not be read further.
// dropped is whether the holder had said that it dropped this desk.
//
// The normal end of a lead is the holder's exit frame, which follow has returned
// on already. An end line is normal when the daemon says that it closes the
// view. The end line "holder-ended" says only that the holder closed the
// connection without an exit frame. A holder that is stopped before its lead has
// ended does that, so it is not a lost view, unless the holder had said that it
// dropped this desk. With any other reason the view was lost. A reason is only
// compared, never shown.
func endState(err error, dropped bool) string {
	var end *viewwire.EndError
	switch {
	case errors.As(err, &end) && end.Reason == viewwire.EndClosing:
		return StateClosed
	case errors.As(err, &end) && end.Reason == viewwire.EndHolderEnded && !dropped:
		return StateHolderEnded
	case errors.Is(err, os.ErrDeadlineExceeded):
		return StateNotReceived
	}
	return StateLost
}
