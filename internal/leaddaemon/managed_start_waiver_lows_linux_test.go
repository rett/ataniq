package leaddaemon

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func init() {
	cgCase("StartWaiverChangedBeforeBind", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		f.m.cfg.DeskRecheck = func(context.Context, StartGrant) error {
			return errors.New("waiver changed since approval")
		}

		r := f.start(card, "waiver-changed")
		if n := len(f.home.calls); n != 0 {
			t.Fatalf("home received %d bind requests after the waiver changed", n)
		}
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"launch-changed"`) {
			t.Fatalf("start receipt = %s, error = %+v", r.Result, r.Error)
		}
	})
}
