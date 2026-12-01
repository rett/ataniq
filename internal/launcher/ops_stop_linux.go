package launcher

import "ataniq/internal/launcher/brokerwire"

// stop serves the operations on a launch's running units.
func (rc *reqCtx) stop(kind byte, req brokerwire.Request) (*brokerwire.OK, *Refusal) {
	return nil, refuse(brokerwire.CodeUnavailable, "the operation is not built")
}
