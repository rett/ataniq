package main

import (
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
)

// What a pane can make fits the frames to a renderer, and what those carry
// fits the holder's frame. The first one below zero does not compile.
const (
	_ = uint(wire.MaxSnapshotData - deskgrid.SnapshotLimit)
	_ = uint(deskgrid.SnapshotLimit - sessionpane.MaxSnapshotBytes)
)

// frameData returns a function that unwraps an encoder's result and fails the
// test on its error.
func frameData(t *testing.T) func([]byte, error) []byte {
	return func(b []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}

// snapshotOf is the snapshot of a holder's pane of that size after output.
func snapshotOf(t *testing.T, cols, rows int, output string) []byte {
	t.Helper()
	p := sessionpane.New(cols, rows, sessionpane.Options{})
	defer p.Close()
	p.Write([]byte(output))
	return frameData(t)(p.AppendSnapshot(nil))
}

// fixtureSnapshot is a blank screen with a window title, which nothing draws.
func fixtureSnapshot(t *testing.T, cols, rows int) []byte {
	t.Helper()
	return snapshotOf(t, cols, rows, "\x1b]2;SNAPSHOT-TEXT\a")
}
