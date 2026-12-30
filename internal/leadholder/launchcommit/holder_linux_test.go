package launchcommit

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

// An empty rendezvous and a pipe suffice to distinguish early refusals
// from reaching the transport. Only the latter can return ErrLink.
func TestStrictAdmittedReservation(t *testing.T) {
	source, gate, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	defer gate.Close()
	for _, mode := range []string{"close", "wrong ACK", "no gate", "cancelled", "facts", "transport"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			r := StrictGateReservation{pending: new(atomic.Pointer[evidencelink.StrictGateReservation])}
			r.pending.Store(new(evidencelink.StrictGateReservation))
			l := syntheticLauncher(t, x.f, os.Getpid()+1)
			pin, owned := l.issue(t, source)
			ack := x.agreement()
			var conn syscall.Conn = gate
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var want error = deliverywire.ErrRefused
			switch mode {
			case "wrong ACK":
				other := x
				other.derived.Want.Session = !other.derived.Want.Session
				ack = other.agreement()
				if ack == (sandboxstart.LaunchEvidence{}) || ack == x.agreement() {
					t.Fatal("need another valid ACK")
				}
			case "no gate":
				conn = nil
			case "cancelled":
				cancel()
				want = context.Canceled
			case "facts":
				x.f.ActualHelloSHA256 = sum(nil)
				want = ErrInvalid
			case "transport":
				want = evidencelink.ErrLink
			}
			rc, pc := r, *pin
			b := rc.ForHolder(x.c, x.f, x.secret, &pc)
			defer b.Close()
			rc, pc = StrictGateReservation{}, FinalProbePin{}
			secret := b.(*strictHolder).pending.Load().secret
			clear(x.secret)
			if mode == "close" {
				b.Close()
			}
			if v, err := b.BindDelivery(ctx, ack, conn); v != nil || err != want {
				t.Fatal("unexpected bind result", err)
			}
			if r.take() != nil || pin.take() != nil || l.calls != 0 || !bytes.Equal(secret, make([]byte, len(secret))) {
				t.Fatal("retained inputs or observed a refused attempt")
			}
			requireClosed(t, owned)
			if v, err := b.BindDelivery(t.Context(), x.agreement(), gate); v != nil || err != deliverywire.ErrRefused {
				t.Fatal("retried reservation", err)
			}
			if _, err := gate.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
		})
	}
}

// The probe expects EOF without release even after a verified exchange.
func TestStrictAdmittedProcess(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	for _, mode := range []string{"admitted", "substitute", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			m := x.matchInputs(t)
			r := reserveGate(t)
			probe := startGateProbe(t, mode)
			expected := probe
			if mode == "substitute" {
				expected = startGateProbe(t, "idle")
			}
			l := peerLauncher(t, x.f, expected.pid())
			pin, owned := l.issue(t, expected.pin)
			b := r.ForHolder(x.c, x.f, x.secret, pin)
			defer b.Close()
			line := make([]byte, len(processReport(mode)))
			if _, err := io.ReadFull(probe.gate, line); err != nil || !bytes.Equal(line, processReport(mode)) {
				t.Fatal("missing gate report", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			v, err := b.BindDelivery(ctx, x.agreement(), probe.gate)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			requireClosed(t, owned)
			if !v.Matches(m.binding, m.approval, m.projection, m.profile, m.want) || r.take() != nil || pin.take() != nil {
				t.Fatal("lost independent inputs or retained pin or reservation")
			}
			var want error
			calls := 2
			switch mode {
			case "substitute":
				want, calls = evidencelink.ErrLink, 1
			case "cancelled":
				cancel()
				want, calls = context.Canceled, 1
			}
			if err := v.Exchange(ctx, line); err != want || l.calls != calls {
				t.Fatal("unexpected exchange", err, l.calls)
			}
			if err := v.Exchange(ctx, line); err != deliverywire.ErrRefused {
				t.Fatal("reused exchange", err)
			}
			v.Close()
			if _, err := probe.gate.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
			probe.wait(t)
			if expected != probe {
				expected.wait(t)
			}
		})
	}
}

func TestDeliveryForHolder(t *testing.T) {
	x := newTrial(t)
	m := x.matchInputs(t)
	matches := func(v sandboxstart.DeliveryVerifier) bool {
		return v.Matches(m.binding, m.approval, m.projection, m.profile, m.want)
	}
	for _, empty := range []*DeliveryExchange{nil, {}} {
		v := empty.ForHolder()
		if matches(v) || v.Exchange(t.Context(), probeReport("original")) != deliverywire.ErrRefused {
			t.Fatal("empty attempt accepted")
		}
		v.Close()
	}

	for _, mode := range []string{"close", "invalid line", "no link"} {
		t.Run(mode, func(t *testing.T) {
			original := DeliveryExchange{state: prepared(t, x)}
			h := original
			v := h.ForHolder()
			h = DeliveryExchange{state: prepared(t, x)}
			other := m.want
			other.Session = !other.Session
			if !matches(v) || v.Matches(m.binding, m.approval, m.projection, m.profile, other) {
				t.Fatal("adapter lost the negotiated requirements")
			}
			switch mode {
			case "close":
				v.Close()
			case "invalid line":
				if err := v.Exchange(t.Context(), processReport("CRLF")); err != deliverywire.ErrRefused {
					t.Fatal("invalid line reached transport", err)
				}
			case "no link":
				// A canonical line reaches the absent transport. Its failure
				// must reach the holder and spend the original attempt.
				if err := v.Exchange(t.Context(), probeReport("original")); err != evidencelink.ErrLink {
					t.Fatal("lost transport error", err)
				}
			}
			if matches(v) || m.matches(&original) || !m.matches(&h) {
				t.Fatal("adapter consumed the wrong attempt")
			}
			v.Close()
			h.Close()
		})
	}
}
