//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"crypto/rand"
	"errors"
	"sync/atomic"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/wire"
)

// The build without the dev launch tag never proves a holder without the spec
// agreement: the call refuses before it draws a nonce or dials.

// devPK4OffDraws counts the nonce draws and reads crypto/rand.
type devPK4OffDraws struct{ n atomic.Int32 }

func (d *devPK4OffDraws) Read(p []byte) (int, error) {
	d.n.Add(1)
	return rand.Read(p)
}

func devPK4OffStates() map[string]activation.State {
	return map[string]activation.State{
		"valid":   {Status: activation.Valid, Verified: &activation.Verified{}},
		"off":     {Status: activation.Off},
		"invalid": {Status: activation.Invalid},
		"zero":    {},
	}
}

func TestDevPK4WaivedOff(t *testing.T) {
	t.Run("AlwaysSpecMissing", func(t *testing.T) {
		for name, act := range devPK4OffStates() {
			t.Run(name, func(t *testing.T) {
				h := pk4MustHolder(t, pk4Config0((&pk4Counted{}).dial))
				st, err := h.pk4ProveWaived(context.Background(), act)
				if !errors.Is(err, errPK4SpecMissing) {
					t.Fatalf("err %v, want errPK4SpecMissing", err)
				}
				if st != (wire.StartStatus{}) {
					t.Fatalf("status %+v, want zero", st)
				}
			})
		}
	})
	t.Run("NothingDialledNothingDrawn", func(t *testing.T) {
		c := &pk4Counted{}
		d := &devPK4OffDraws{}
		f := pk4NewFake(t)
		n := pk4NewNet(f.peer)
		cfg := pk4Config0(c.dial)
		cfg.Nonce = d
		h := pk4MustHolder(t, cfg)
		cfgNet := pk4Config0(n.dial)
		cfgNet.Nonce = d
		hn := pk4MustHolder(t, cfgNet)
		for _, act := range devPK4OffStates() {
			for _, holder := range []*pk4Holder{h, hn} {
				if _, err := holder.pk4ProveWaived(context.Background(), act); !errors.Is(err, errPK4SpecMissing) {
					t.Fatalf("err %v, want errPK4SpecMissing", err)
				}
			}
		}
		if c.calls.Load() != 0 || n.calls.Load() != 0 || d.n.Load() != 0 {
			t.Fatalf("%d and %d dials and %d draws, want none", c.calls.Load(), n.calls.Load(), d.n.Load())
		}
		if seen := n.wait(t); len(seen) != 0 {
			t.Fatalf("the holder's net saw %d connections", len(seen))
		}
	})
}
