package ownerwire

import (
	"strings"
	"testing"
)

// The gate's own values are held to the rules the owner channel's service has
// always held them to (the service's TestAGateOfTheWrongFormIsRefused holds
// the same cases through its calls).
func TestGateValid(t *testing.T) {
	good := Gate{Instance: strings.Repeat("9f", 32), Origin: "https://seat.example", RPID: "seat.example"}
	with := func(f func(*Gate)) Gate {
		g := good
		f(&g)
		return g
	}
	t.Run("Accepts", func(t *testing.T) {
		for _, g := range []Gate{
			good,
			with(func(g *Gate) { g.Origin, g.RPID = "https://a", "a" }),
			with(func(g *Gate) { g.Origin, g.RPID = "https://a-b.c0.example", "a-b.c0.example" }),
			with(func(g *Gate) { h := strings.Repeat("a", 253); g.Origin, g.RPID = "https://"+h, h }),
		} {
			if !g.Valid() {
				t.Errorf("%+v is refused", g)
			}
		}
	})
	t.Run("RefusesBadInstance", func(t *testing.T) {
		for name, g := range map[string]Gate{
			"empty":      with(func(g *Gate) { g.Instance = "" }),
			"short":      with(func(g *Gate) { g.Instance = good.Instance[:63] }),
			"long":       with(func(g *Gate) { g.Instance = good.Instance + "0" }),
			"not hex":    with(func(g *Gate) { g.Instance = strings.Repeat("g", 64) }),
			"zero value": {},
		} {
			if g.Valid() {
				t.Errorf("%s: %+v is accepted", name, g)
			}
		}
	})
	t.Run("RefusesNonHTTPS", func(t *testing.T) {
		for _, o := range []string{"http://seat.example", "seat.example", "", "https:/seat.example", "HTTPS://seat.example", "https://"} {
			g := with(func(g *Gate) { g.Origin = o })
			if g.Valid() {
				t.Errorf("origin %q is accepted", o)
			}
			g.RPID = strings.TrimPrefix(o, "https://")
			if g.Valid() {
				t.Errorf("origin %q with its own host is accepted", o)
			}
		}
	})
	t.Run("RefusesPort", func(t *testing.T) {
		g := with(func(g *Gate) { g.Origin, g.RPID = "https://seat.example:8443", "seat.example:8443" })
		if g.Valid() {
			t.Errorf("%+v is accepted", g)
		}
	})
	t.Run("RefusesUpperCase", func(t *testing.T) {
		for name, g := range map[string]Gate{
			"instance": with(func(g *Gate) { g.Instance = strings.ToUpper(g.Instance) }),
			"host":     with(func(g *Gate) { g.Origin, g.RPID = "https://Seat.example", "Seat.example" }),
		} {
			if g.Valid() {
				t.Errorf("%s: %+v is accepted", name, g)
			}
		}
	})
	t.Run("RefusesRPIDMismatch", func(t *testing.T) {
		for _, r := range []string{"", "other.example", "seat.example.", "eat.example", "seat.example:443"} {
			g := with(func(g *Gate) { g.RPID = r })
			if g.Valid() {
				t.Errorf("rpid %q is accepted", r)
			}
		}
	})
	t.Run("RefusesOverlongHost", func(t *testing.T) {
		h := strings.Repeat("a", 254)
		g := with(func(g *Gate) { g.Origin, g.RPID = "https://"+h, h })
		if g.Valid() {
			t.Errorf("a host of %d bytes is accepted", len(h))
		}
		// Other bytes a host may not hold, in an origin whose host is the id.
		for _, h := range []string{"seat_example", "seat example", "seat/example", "seat.exämple", "seat.example\n"} {
			g := with(func(g *Gate) { g.Origin, g.RPID = "https://"+h, h })
			if g.Valid() {
				t.Errorf("host %q is accepted", h)
			}
		}
	})
}
