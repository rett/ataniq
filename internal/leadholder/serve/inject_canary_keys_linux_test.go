//go:build linux && (ataniq_canary || ataniq_devlaunch)

package serve

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

// TestInjectEventKeys: the answer's event and the late event say in their state
// how many removal keys were written, after what was written of the message, in
// a form that the log keeps as it is. Without keys the raw line holds the state
// it always held, and no line of the log has a new member.
func TestInjectEventKeys(t *testing.T) {
	notReady := wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonNotReady, Written: wire.InjectWrittenNothing}
	partial := wire.InjectResult{Outcome: wire.InjectOutcomeUncertain, Reason: wire.InjectReasonNotSubmitted, Written: wire.InjectWrittenPartial}
	composer := wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonComposer, Written: wire.InjectWrittenNothing}
	withKeys := func(r wire.InjectResult, n int) wire.InjectResult {
		r.Keys = n
		return r
	}
	for name, tc := range map[string]struct {
		res   wire.InjectResult
		state string
	}{
		"not ready, no keys":     {notReady, "written-nothing"},
		"not ready, three keys":  {withKeys(notReady, 3), "written-nothing_keys-3"},
		"composer":               {composer, "written-nothing"},
		"not submitted, a key":   {withKeys(partial, 1), "written-partial_keys-1"},
		"submitted, no keys":     {submitted(), "written-whole"},
		"submitted, the most":    {withKeys(submitted(), wire.MaxInjectKeys), "written-whole_keys-" + strconv.Itoa(wire.MaxInjectKeys)},
		"unknown, a key":         {withKeys(injectUnknown("sample detail"), 1), "written-unknown_keys-1"},
		"more than the wire has": {withKeys(submitted(), wire.MaxInjectKeys+1), ""},
	} {
		invalid := tc.res.Validate() != nil
		// check looks at the last of n events and at its line in the file.
		check := func(t *testing.T, e *env, n int, prefix, state string) {
			t.Helper()
			evs := e.injectEvents(n)
			if len(evs) != n {
				t.Fatalf("events %+v, want %d", evs, n)
			}
			outcome, reason := prefix+string(tc.res.Outcome), string(tc.res.Reason)
			if invalid {
				outcome, reason = "uncertain", "died"
				if prefix != "" {
					outcome, reason = prefix+"invalid", ""
				}
			}
			ev := evs[n-1]
			if ev.State != state || ev.Outcome != outcome || ev.Reason != reason {
				t.Errorf("the event is %+v, want %q, %q with the state %q", ev, outcome, reason, state)
			}
			raw, err := os.ReadFile(filepath.Join(e.logDir, eventlog.FileName))
			if err != nil {
				t.Fatal(err)
			}
			if state != "" && !strings.Contains(string(raw), `"state":"`+state+`"`) {
				t.Errorf("the state %q is in no line of the log", state)
			}
			if strings.Contains(string(raw), `"keys"`) {
				t.Error("a line of the log has a member of its own for the keys")
			}
			e.noTextInLog()
		}
		t.Run("answer: "+name, func(t *testing.T) {
			e := canaryEnv(t, &fakeDeliverer{fn: func(context.Context, string, string) wire.InjectResult { return tc.res }})
			r := e.mustControl(injectReq("inj-keys"))
			want, state := tc.res, tc.state
			if invalid {
				want, state = resultUnencodable, "written-unknown"
			}
			if !r.OK || r.Inject == nil || *r.Inject != want {
				t.Fatalf("answer %+v, want ok with %+v", r, want)
			}
			check(t, e, 2, "", state)
		})
		t.Run("late: "+name, func(t *testing.T) {
			release := make(chan struct{})
			e := canaryEnv(t, &fakeDeliverer{fn: func(ctx context.Context, _, _ string) wire.InjectResult {
				<-ctx.Done()
				<-release
				return tc.res
			}})
			e.srv.inj.timeout.Store(int64(100 * time.Millisecond))
			if r := e.mustControl(injectReq("inj-keys")); !r.OK || r.Inject == nil || *r.Inject != resultTimedOut {
				t.Fatalf("answer %+v, want ok with %+v", r, resultTimedOut)
			}
			close(release)
			e.waitGateOpen()
			check(t, e, 3, "late-", tc.state)
		})
	}
}
