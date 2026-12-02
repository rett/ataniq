package homeserve

import (
	"context"

	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// Ready makes the witness read of the handshake (N1 section 2.3 step 4), when
// the read bucket allows, with the connection's challenge for no nonce. With
// the bucket empty it serves the installed view. It names the witness session
// and fence the view shows.
func (b *Backend) Ready(ctx context.Context, s homegate.Session) (homegate.ReadyBody, error) {
	if b.isFenced() {
		return homegate.ReadyBody{}, refusedFenced()
	}
	view, _, ok, err := b.read(ctx, s.Challenge(nil))
	if err != nil {
		return homegate.ReadyBody{}, err
	}
	if !ok {
		return homegate.ReadyBody{}, refusal(homegate.CodeWitnessStale,
			"no witness view is installed and the read budget is empty", true, 0)
	}
	cur := view.View.Current
	return homegate.ReadyBody{
		SessionKeyID: cur.SessionKeyID,
		Fence:        frame.Counter(cur.Fence),
		// Ready carries no caller nonce: its read is never nonce-bound.
		Witness: b.wireView(view, true, false),
	}, nil
}

// read makes a challenged witness read when the bucket allows and returns it
// with bound true; otherwise, or when the read fails short of fencing, it
// returns the installed view, if any, with bound false. A fenced read fences
// the backend and is refused.
func (b *Backend) read(ctx context.Context, challenge [32]byte) (view enrollment.WitnessRead, bound, ok bool, err error) {
	if b.takeRead() {
		v, err := b.cfg.Store.WitnessView(ctx, checkpoint.ID(challenge))
		if err == nil {
			return v, true, true, nil
		}
		b.observe(err)
		if b.isFenced() {
			return view, false, false, refusedFenced()
		}
	}
	view, ok = b.cfg.Store.LastWitnessView()
	return view, false, ok, nil
}

// wireView is the witness view as the gate carries it. Without a view the
// state is "none", the receipt empty and the instant 0.
func (b *Backend) wireView(view enrollment.WitnessRead, ok, bound bool) homegate.WitnessView {
	if !ok {
		return homegate.WitnessView{State: "none", BootID: b.cfg.BootID}
	}
	return homegate.WitnessView{
		State:          view.View.Current.Status,
		FreshReceipt:   FormatReceipt(view.View.Fresh),
		SentBoottimeNS: frame.Counter(view.SentBoottimeNS),
		BootID:         b.cfg.BootID,
		NonceBound:     bound,
	}
}
