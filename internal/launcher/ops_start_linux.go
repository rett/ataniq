package launcher

import "ataniq/internal/launcher/brokerwire"

// startHolder is built in the next part.
func (rc *reqCtx) startHolder(req *brokerwire.StartRequest) (*brokerwire.OK, *Refusal) {
	return nil, refuse(brokerwire.CodeUnavailable, "start-holder is not built")
}
