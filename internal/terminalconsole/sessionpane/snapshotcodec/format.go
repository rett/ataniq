// Package snapshotcodec decodes bounded terminal state without access to
// the pane, the desk, or the holder. Callers must also validate the decoded
// state through Emulator.SetState before displaying any of its cells.
package snapshotcodec

import (
	"errors"

	"github.com/charmbracelet/x/vt"
)

// Shared format limits for snapshot and recent-row readers and writers.
const (
	Version           = 1
	MinCols, MinRows  = 2, 1
	MaxCols, MaxRows  = 500, 200
	MaxTitle          = 256
	MaxSnapshotBytes  = 19<<20 - 8
	MaxRecentRowBytes = 48 << 10
	StyleBytes        = 2 + 3*5
	maxCellWidth      = vt.MaxCellWidth
)

type styleKey [StyleBytes]byte

// Color tags on the wire.
const (
	ColorNone = iota
	ColorBasic
	ColorIndexed
	ColorRGBA
	ColorCMYK
	ColorAlpha
)

// The errors of the decoders. The pane re-exports both (sessionpane.ErrBadSnapshot
// and ErrBadRecentRow), so errors.Is finds either under either name.
var (
	// ErrBadSnapshot is wrapped by every refusal of Decode: bytes that are not
	// a snapshot, or that hold a value over a limit.
	ErrBadSnapshot = errors.New("sessionpane: invalid snapshot")
	// ErrBadRecentRow is wrapped by every refusal of DecodeRecentRow.
	ErrBadRecentRow = errors.New("sessionpane: invalid recent row")
)
