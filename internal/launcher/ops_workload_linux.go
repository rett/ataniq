package launcher

import "ataniq/internal/launcher/brokerwire"

// startWorkload is built in a later part.
func (rc *reqCtx) startWorkload(req *brokerwire.StartRequest) (*brokerwire.OK, *Refusal) {
	return nil, refuse(brokerwire.CodeUnavailable, "start-workload is not built")
}
