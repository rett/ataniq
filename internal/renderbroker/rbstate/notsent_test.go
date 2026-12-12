package rbstate

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// Finding 3 of the 2026-12-10 review: a Transport's refusal before the send
// (ErrNotSent) is not booked as possibly sent where formats.md gives the
// case a refusal. A missing key is refused at admission and by the
// send-time recheck (execute_test.go, admit_test.go), and a key that goes
// between the recheck and the send is the same refusal at send: units
// released, the attempt discharged, the call consumed. An unclassified refusal before the send keeps the
// reservation, as does a failure after the request was written.
func TestNotSent(t *testing.T) {
	noKey := fmt.Errorf("transport refusal: %w", ErrNoKey)
	if !errors.Is(noKey, ErrNotSent) {
		t.Fatal("ErrNoKey does not wrap ErrNotSent")
	}

	t.Run("a key gone at the send of an immediate launch is refused at send", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(step{err: noKey})
		a := e.send(t, "att-1", "intent-1", nil, false)
		r := e.provided(t, a, 1, rbrecord.CredentialPolicy, "unsupported", "open")
		sends(t, e.m.transport, "submit")
		if r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil || r.Usage.Source != "derived" ||
			r.Units.Reserved != 0 || r.Cumulative.ReservedOpen != 0 || r.Cumulative.Calls != 1 {
			t.Fatalf("receipt %+v", r)
		}
		if got := e.attempt(t, "att-1"); got.Phase != PhaseRefused || got.SlotsLeft != 0 || got.Reserved != 0 {
			t.Fatalf("attempt %+v", got)
		}
		if e.b.Down() {
			t.Fatal("the broker went down")
		}
	})

	t.Run("a key gone at the send of a deferred execution is refused at send", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		e.m.transport.script(step{err: noKey})
		e.refusedAtSend(t, "att-1", 1, rbrecord.CredentialPolicy, "unsupported", "open")
		sends(t, e.m.transport, "submit")
	})

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"another refusal before the send", fmt.Errorf("request refused: %w", ErrNotSent)},
		{"wall clock during the exchange", ErrWallClock},
		{"deadline during the exchange", context.DeadlineExceeded},
		{"a connection lost after the send", ErrConnectionLost},
		{"any other failure", errors.New("tls: handshake failure")},
	} {
		t.Run(tc.name+" stays uncertain", func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.m.transport.script(step{err: tc.err})
			r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.ProviderNoAnswer, "uncertain", "open")
			sends(t, e.m.transport, "submit")
			if r.Units.Reserved != 1 || r.Cumulative.ReservedOpen != 1 {
				t.Fatalf("receipt %+v", r)
			}
			if got := e.attempt(t, "att-1"); got.Phase != PhaseUncertain || got.Reserved != 1 {
				t.Fatalf("attempt %+v", got)
			}
		})
	}
}
