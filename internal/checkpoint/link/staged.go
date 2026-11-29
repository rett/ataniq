package link

import (
	"context"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link/internal/frame"
)

// StagedSubmitter submits an advance whose session proof an earlier process
// signed. A restarted home holds the old session's proof in its stage file but
// never the old session's key; the proof is a signature over the exact
// canonical advance body, so it stays valid for as long as the witness still
// holds that session and the predecessor state.
type StagedSubmitter interface {
	// SubmitAdvance signs the home half afresh, with this handle's home key,
	// and forwards the stored session proof verbatim under the advance's own
	// mutation ID. The witness accepts it only when the proof verifies against
	// its current session key. A retry of an advance the witness already
	// committed returns the original receipt.
	SubmitAdvance(ctx context.Context, q cp.Advance, sessionProof []byte) (cp.Receipt, error)
}

var _ StagedSubmitter = (*client)(nil)

func (c *client) SubmitAdvance(ctx context.Context, q cp.Advance, sessionProof []byte) (cp.Receipt, error) {
	if q.Expected.Slot != c.slot {
		return cp.Receipt{}, &cp.Reason{Kind: cp.Unauthorized}
	}
	if len(sessionProof) == 0 {
		return cp.Receipt{}, &cp.Reason{Kind: cp.InvalidRequest}
	}
	b, err := q.Body(c.wid)
	if err != nil {
		return cp.Receipt{}, err
	}
	hs, err := c.keys.signHome(b)
	if err != nil {
		return cp.Receipt{}, err
	}
	return c.rawSubmit(ctx, frame.Advance, c.slot, c.keys.home, b, hs, sessionProof)
}
