package homeserve

import (
	"context"

	"ataniq/internal/checkpoint"
)

// Refresh makes the home's own session-renewing witness read and installs it
// as the view a launch is issued on. The store draws the challenge. It never
// draws on the read bucket. A failure other than fenced leaves the installed
// view to age; fenced closes Fenced and returns ErrFenced, as every later
// call does.
func (b *Backend) Refresh(ctx context.Context) error {
	if b.isFenced() {
		return ErrFenced
	}
	_, err := b.cfg.Store.WitnessView(ctx, checkpoint.ID{})
	if b.observe(err); b.isFenced() {
		return ErrFenced
	}
	return err
}

// Run refreshes the witness view at once and then every RefreshEvery, and
// after each refresh wakes the watches whose ledger or launch sequence moved.
// It returns nil after Close, the context's error when ctx ends and ErrFenced
// once the home is fenced.
func (b *Backend) Run(ctx context.Context) error {
	ticks, stop := b.ticks(RefreshEvery)
	defer stop()
	for {
		b.Refresh(ctx)
		if b.isFenced() {
			return ErrFenced
		}
		b.Changed()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.done:
			return nil
		case <-b.fenced:
			return ErrFenced
		case <-ticks:
		}
	}
}
