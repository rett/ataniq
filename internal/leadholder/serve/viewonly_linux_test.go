package serve

import (
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// A ViewOnly holder takes nothing for the agent's terminal, by no operation and no
// frame, before and after a viewer came. It can be watched and stopped.
func TestViewOnly(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo; wait", func(o *envOpts) { o.cfg = func(c *Config) { c.ViewOnly = true } })
	waitScreen(t, e.sess, "READY")
	closed := func(when string) {
		t.Helper()
		tk, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			req  wire.Request
			want string
		}{
			{wire.Request{Op: wire.OpTicket, Role: wire.RoleWriter, Ticket: tk}, wire.CodeWriterRefused},
			{wire.Request{Op: wire.OpInject, CommandID: "send", MessageID: "msg-1", Text: "[ataniq-msg id=msg-1 x]\ny"}, wire.CodeDisabled},
			{wire.Request{Op: wire.OpInterrupt, CommandID: "key"}, wire.CodeDisabled},
			// It takes the place of a writer away and gives none.
			{wire.Request{Op: wire.OpReleaseWriter, CommandID: "release"}, ""},
			{wire.Request{Op: wire.OpTicket, Role: wire.RoleWriter, Ticket: tk}, wire.CodeWriterRefused},
		} {
			c.req.Epoch = testEpoch
			if r := e.mustControl(c.req); r.OK != (c.want == "") || r.Code != c.want {
				t.Errorf("%s, %s: %+v, want %q", when, c.req.Op, r, c.want)
			}
		}
	}
	closed("with nobody there")
	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	v.waitText("READY")
	closed("with a viewer")
	v.input("x")
	v.paste("y")
	v.resize(120, 40)
	e.waitCount(cntViewerInput, 3)
	if v.lastRole().Role != wire.RoleViewer {
		t.Errorf("the viewer became %+v", v.lastRole())
	}
	waitQuiet(t, e.sess)
	if got := rxBytes(screenText(e.sess)); len(got) != 0 {
		t.Errorf("the agent received %q", got)
	}
	if cols, rows := e.sess.Size(); cols != 100 || rows != 30 {
		t.Errorf("the session became %dx%d", cols, rows)
	}
	if r := e.mustControl(wire.Request{Op: wire.OpStop, Epoch: testEpoch, CommandID: "stop"}); !r.OK {
		t.Errorf("a stop: %+v", r)
	}
	select {
	case <-e.sess.Done():
	case <-time.After(20 * time.Second):
		t.Error("the agent was not stopped")
	}
}
