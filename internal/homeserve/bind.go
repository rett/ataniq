package homeserve

import (
	"context"

	"ataniq/internal/homegate"
)

// BindLaunch serves bind-launch. The issue of a launch record is not built
// yet: every request is refused activation-off and no record is written.
func (b *Backend) BindLaunch(ctx context.Context, s homegate.Session, req homegate.BindLaunchBody) (homegate.Raw, error) {
	if b.isFenced() {
		return nil, refusedFenced()
	}
	return nil, refusal(homegate.CodeActivationOff, "bind-launch is not built", false, 0)
}
