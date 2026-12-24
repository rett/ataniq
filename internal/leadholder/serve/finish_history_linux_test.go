//go:build linux

package serve

import (
	"io"
	"slices"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
)

// TestFinishDropsQueuedHistory: a viewer that does not read until the session
// ends gets the State and the Exit record, and not the recent rows that were
// still queued for it. Rows that its sender had already taken go out whole
// before them. The queue's byte count is the one without the rows, which cost
// it nothing.
func TestFinishDropsQueuedHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		taken bool // the sender took the History before the end
		want  []byte
	}{
		"queued": {false, []byte{wire.TypeSnapshot, wire.TypeModes, wire.TypeSize, wire.TypeState, wire.TypeRole,
			wire.TypeCheck, wire.TypeState, wire.TypeExit}},
		"being written": {true, []byte{wire.TypeSnapshot, wire.TypeHistory, wire.TypeModes, wire.TypeSize, wire.TypeState, wire.TypeRole,
			wire.TypeCheck, wire.TypeState, wire.TypeExit}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "raw; flood 0 12800 1; say READY; wait", keepRecent(50), func(o *envOpts) { o.noServe = true })
			waitScreen(t, e.sess, "READY")
			waitQuiet(t, e.sess)
			s := e.srv
			r := &hubRig{t: t, s: s}

			// The viewer, whose pipe takes no byte until the test reads.
			c := &client{s: s, wake: make(chan struct{}, 1), role: wire.RoleViewer, name: "slow"}
			s.mu.Lock()
			s.clients[c] = struct{}{}
			s.startWaitLocked(c, s.now())
			s.mu.Unlock()
			e.sess.Screen(func(p *sessionpane.Pane, pos uint64) {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.pointLocked(p, pos, s.now())
			})
			histories := func() (n int) {
				s.mu.Lock()
				defer s.mu.Unlock()
				for _, it := range c.q {
					if it.typ == wire.TypeHistory {
						n++
					}
				}
				return n
			}
			if n := histories(); n != 1 {
				t.Fatalf("%d histories are queued for the viewer, want 1", n)
			}
			rd := wire.NewReader(r.startSender(c), wire.ToClient)
			var got []byte
			if tc.taken {
				got = append(got, nextFrame(t, rd, wire.TypeSnapshot).Type)
				poll(t, func() string { return "the sender taking the history" }, func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return c.histOut
				})
			}
			s.mu.Lock()
			bytesBefore := c.qBytes
			s.mu.Unlock()

			if err := e.sess.Close(); err != nil {
				t.Fatal(err)
			}
			finished := make(chan struct{})
			go func() { defer close(finished); s.finishSession() }()
			poll(t, func() string { return "the end of the session in the queue" }, func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				return c.draining
			})
			if n := histories(); n != 0 {
				t.Errorf("%d histories are queued after the end", n)
			}
			s.mu.Lock()
			// The sender may have taken the snapshot since: it costs nothing too.
			if c.qBytes != bytesBefore {
				t.Errorf("the queue counts %d bytes, want the %d of before", c.qBytes, bytesBefore)
			}
			s.mu.Unlock()

			for {
				f, err := rd.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("after the frames %q: %v", got, err)
				}
				got = append(got, f.Type)
				if f.Type == wire.TypeHistory {
					if h, err := wire.DecodeHistory(f.Payload); err != nil || h.Rows() != 50 {
						t.Errorf("the history under way has %d rows, %v; want all 50", h.Rows(), err)
					}
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the viewer got the frames %q, want %q", got, tc.want)
			}
			// The rig's client has no reader that takes it out when it is done.
			s.mu.Lock()
			s.removeLocked(c, "test-over", "", "", "")
			s.mu.Unlock()
			select {
			case <-finished:
			case <-time.After(patience):
				t.Fatal("the end of the session did not return")
			}
		})
	}
}
