package launcher

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
)

// client returns the daemon's client over the rig's server: each request is
// one pipe served by ServeConn, as over the broker socket, and the server's
// end reads as root.
func (rg *rig) client() *client.Client {
	rg.t.Helper()
	var wg sync.WaitGroup
	rg.t.Cleanup(wg.Wait)
	c, err := client.New(client.Config{
		Dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			wg.Add(1)
			go func() {
				defer wg.Done()
				rg.srv.ServeConn(context.Background(), c2)
			}()
			return c1, nil
		},
		Peers:   &peercred.Fake{Cred: peercred.Cred{UID: 0, GID: 0, PID: 1, Cgroup: "/system.slice/ataniq-launcher.service"}},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		rg.t.Fatal(err)
	}
	return c
}

// failObservation makes the first observation's append fail: the sync of the
// consumed record after the start's result line is the observation's.
func failObservation(t *testing.T, rg *rig) {
	var mu sync.Mutex
	armed, n := false, 0
	rg.units.onStart = func(leadunit.Spec) {
		mu.Lock()
		armed = true
		mu.Unlock()
	}
	old := syncFile
	syncFile = func(f *os.File) error {
		mu.Lock()
		fail := false
		if armed && f.Name() == consumedFileName {
			n++
			fail = n == 2
		}
		mu.Unlock()
		if fail {
			return errors.New("test: the record cannot be synced")
		}
		return old(f)
	}
	t.Cleanup(func() { syncFile = old })
}

func init() {
	// Each failure of the launcher after a start that may have been delivered
	// (the result's append, the first observation's append, the go-file's
	// removal) is start-lost, which the client reads as leadunit.ErrReplyLost
	// and never as leadunit.ErrUnavailable (a start that was never sent). The
	// manager started the unit in every case. A start the manager refused is
	// positive evidence that nothing started, and keeps unavailable.
	addCase("bound", "PostSendFailureIsStartLost", func(t *testing.T) {
		ctx := context.Background()
		cases := []struct {
			name   string
			arm    func(t *testing.T, rg *rig)
			result bool // the result line was written
		}{
			{"ResultAppend", func(t *testing.T, rg *rig) {
				rg.units.onStart = func(leadunit.Spec) { rg.srv.store.failed = errors.New("test: the record cannot be written") }
			}, false},
			{"FirstObservation", failObservation, true},
			{"GoFileRemoval", func(t *testing.T, rg *rig) {
				rg.failRemove = func(string) error { return errors.New("test: the go-file cannot be removed") }
			}, true},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				// Over the wire.
				rg := newRig(t)
				c.arm(t, rg)
				line, rec := testRecord(t, recOpts{act: rg.actSpec})
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
				if rg.starts() != 1 || !rg.fake.Loaded(rec.Unit.Name) {
					t.Fatalf("the manager did not start the unit: %d starts", rg.starts())
				}
				if c.result {
					kinds := rg.recordKinds()
					if !contains(kinds, "result "+rec.Unit.Name+" "+outcomeOK) {
						t.Errorf("records %q", kinds)
					}
				}

				// Through the daemon's client.
				rg = newRig(t)
				c.arm(t, rg)
				line, rec = testRecord(t, recOpts{act: rg.actSpec})
				l, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
				if err != nil {
					t.Fatal(err)
				}
				st, err := l.Start(ctx, leadunit.Spec{Unit: rec.Unit.Name})
				if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnavailable) || st.Unit != "" {
					t.Fatalf("client: %+v %v", st, err)
				}
				var r *client.Refusal
				if !errors.As(err, &r) || r.Code != brokerwire.CodeStartLost {
					t.Errorf("client: %v is not the refusal start-lost", err)
				}
				if rg.starts() != 1 {
					t.Errorf("%d starts", rg.starts())
				}
			})
		}

		t.Run("RefusedStartKeepsUnavailable", func(t *testing.T) {
			rg := newRig(t)
			rg.units.onStart = func(leadunit.Spec) { rg.srv.store.failed = errors.New("test: the record cannot be written") }
			line, rec := testRecord(t, recOpts{act: rg.actSpec})
			rg.fake.FailNextStart(rec.Unit.Name, leadunit.ErrUnavailable)
			l, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
			if err != nil {
				t.Fatal(err)
			}
			_, err = l.Start(ctx, leadunit.Spec{Unit: rec.Unit.Name})
			if !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, leadunit.ErrReplyLost) {
				t.Fatalf("client: %v", err)
			}
			if rg.fake.Loaded(rec.Unit.Name) {
				t.Error("a unit was started")
			}
		})
	})
}

func init() {
	// A start the manager accepted whose State the launcher cannot bind to the
	// launch (leadunit.MatchBound refuses it, or it names no invocation or no
	// control group yet, as a Type=exec job still queued) is start-lost, which
	// the client reads as leadunit.ErrReplyLost: the unit may run. Never
	// unbound, which the client reads as leadunit.ErrUnbound and the daemon as
	// a start that started nothing. Neither the observation is written nor the
	// go-file removed; a later observe records the unit once it shows whole.
	addCase("bound", "DeliveredStartNotBoundIsStartLost", func(t *testing.T) {
		ctx := context.Background()
		cases := []struct {
			name  string
			tweak func(*leadunit.State)
		}{
			{"MatchBoundMismatch", func(st *leadunit.State) { st.Slice = "other.slice" }},
			{"NoInvocationYet", func(st *leadunit.State) { st.InvocationID = "" }},
			{"NoControlGroupYet", func(st *leadunit.State) { st.ControlGroup, st.ControlGroupID = "", "" }},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				// The holder, over the wire.
				rg := newRig(t)
				rg.units.tweakStart = c.tweak
				line, rec := testRecord(t, recOpts{act: rg.actSpec})
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
				if rg.starts() != 1 || !rg.fake.Loaded(rec.Unit.Name) {
					t.Fatalf("the manager did not start the unit: %d starts", rg.starts())
				}
				kinds := rg.recordKinds()
				if !contains(kinds, "result "+rec.Unit.Name+" "+outcomeOK) || contains(kinds, "observed "+rec.Unit.Name) {
					t.Errorf("records %q", kinds)
				}
				if present, err := rg.srv.cfg.GoFiles.Present(rec.Unit.Name); err != nil || !present {
					t.Errorf("the go-file of a unit that may run is gone: %v %v", present, err)
				}
				// The daemon inspects: once the unit shows whole, observe records it.
				rg.units.tweakStart = nil
				rg.mustOK(rg.observe(line, rec.Unit.Name))
				if kinds := rg.recordKinds(); !contains(kinds, "observed "+rec.Unit.Name) {
					t.Errorf("after observe, records %q", kinds)
				}

				// The workload, over the wire.
				rg = newRig(t)
				l := rg.startLead(1, 'a')
				rg.units.tweakStart = c.tweak
				ok, ref = rg.startWorkload(l.line)
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
				if rg.starts() != 2 || !rg.fake.Loaded(l.workload) {
					t.Fatalf("the manager did not start the workload: %d starts", rg.starts())
				}

				// Through the daemon's client.
				rg = newRig(t)
				rg.units.tweakStart = c.tweak
				line, rec = testRecord(t, recOpts{act: rg.actSpec})
				cl, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
				if err != nil {
					t.Fatal(err)
				}
				st, err := cl.Start(ctx, leadunit.Spec{Unit: rec.Unit.Name})
				if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnbound) || st.Unit != "" {
					t.Fatalf("client: %+v %v", st, err)
				}
				var r *client.Refusal
				if !errors.As(err, &r) || r.Code != brokerwire.CodeStartLost {
					t.Errorf("client: %v is not the refusal start-lost", err)
				}
				if rg.starts() != 1 {
					t.Errorf("%d starts", rg.starts())
				}
			})
		}
	})
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
