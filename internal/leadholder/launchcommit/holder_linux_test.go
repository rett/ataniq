package launchcommit

import (
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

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
