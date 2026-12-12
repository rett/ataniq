// Package vectortest supplies the one-event boundary for conformance tests.
package vectortest

import (
	"testing"

	"ataniq/internal/renderbroker/rbstate/internal/vectorchallenge"
)

type Boundary struct {
	CheckpointFunc func(string)
	OmitForEvent   func() bool
}

func (b Boundary) Checkpoint(point string) { b.CheckpointFunc(point) }
func (b Boundary) OmitOwnerRequestCheck(vectorchallenge.Challenge) bool {
	return testing.Testing() && b.OmitForEvent()
}
