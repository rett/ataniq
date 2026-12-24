//go:build linux && (ataniq_canary || ataniq_devlaunch)

package serve

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// statusJSON is the status the control server answers, as the wire carries
// it, and its member takes_messages as the client decodes it.
func statusJSON(t *testing.T, e *env) (string, bool) {
	t.Helper()
	st := e.mustControl(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}).Status
	if st == nil {
		t.Fatal("the answer carries no status")
	}
	b, err := json.Marshal(e.srv.status())
	if err != nil {
		t.Fatal(err)
	}
	return string(b), st.TakesMessages
}

// TestInjectStatusTakesMessages: the status says takes_messages exactly
// while a deliverer was given and its TakesMessages says yes, and follows that
// answer at every request.
func TestInjectStatusTakesMessages(t *testing.T) {
	var on atomic.Bool
	e := canaryEnv(t, &fakeDeliverer{}, func(o *envOpts) {
		prev := o.cfg
		o.cfg = func(c *Config) {
			if prev != nil {
				prev(c)
			}
			c.TakesMessages = on.Load
		}
	})
	for _, want := range []bool{false, true, false, true} {
		on.Store(want)
		raw, got := statusJSON(t, e)
		if got != want || strings.Contains(raw, `"takes_messages"`) != want {
			t.Errorf("with the answer %v the status says %v: %s", want, got, raw)
		}
	}
}

// TestInjectStatusCanaryHolder: a deliverer without TakesMessages, as the
// canary holder gives it, and a TakesMessages without a deliverer, leave the
// status as it was before the member existed: the member is not written.
func TestInjectStatusCanaryHolder(t *testing.T) {
	t.Run("deliverer only", func(t *testing.T) {
		e := canaryEnv(t, &fakeDeliverer{})
		if raw, got := statusJSON(t, e); got || strings.Contains(raw, "takes_messages") {
			t.Errorf("the canary holder's status says takes_messages: %s", raw)
		}
	})
	t.Run("no deliverer", func(t *testing.T) {
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
			o.cfg = func(c *Config) { c.TakesMessages = func() bool { return true } }
		})
		waitScreen(t, e.sess, "READY")
		if raw, got := statusJSON(t, e); got || strings.Contains(raw, "takes_messages") {
			t.Errorf("a holder without a deliverer says takes_messages: %s", raw)
		}
	})
}
