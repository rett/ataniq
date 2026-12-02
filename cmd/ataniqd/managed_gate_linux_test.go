package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/homeclient"
	"ataniq/internal/hostlayout"
	"ataniq/internal/seatgate"
)

func TestManagedGate(t *testing.T) {
	t.Run("RootPinsWithoutAnchor", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		l := hostlayout.Current()
		if mc.SeatPins != l.SeatPins || mc.RosterAnchor != l.RosterAnchor {
			t.Fatalf("pins %s, anchor %s", mc.SeatPins, mc.RosterAnchor)
		}
		// The layout's anchor is not on this host's path under test: the run
		// names a temporary one that does not exist.
		c := runComposed(t, mc, filepath.Join(r.base, "anchor"), nil)
		if !slices.Equal(c.pinsRead, []string{l.SeatPins}) || len(c.served) != 1 || !slices.Equal(c.served[0].Pins, []string{runSeatPin}) {
			t.Fatalf("pins read %v, served %d", c.pinsRead, len(c.served))
		}
		if c.served[0].Addr != r.cfg.SeatGate.Address {
			t.Fatalf("the gate listens on %s", c.served[0].Addr)
		}
	})

	t.Run("AnchorTurnsTheGateOff", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		anchor := filepath.Join(r.base, "anchor")
		if err := os.WriteFile(anchor, []byte("anchor\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		c := runComposed(t, mc, anchor, nil)
		if len(c.pinsRead) != 0 || len(c.served) != 0 || !strings.Contains(c.text(), "roster anchor") {
			t.Fatalf("pins read %v, served %d, log:\n%s", c.pinsRead, len(c.served), c.text())
		}
		if _, err := os.Lstat(filepath.Join(mc.GateDir, "keys.log")); !os.IsNotExist(err) {
			t.Fatalf("the key list was opened: %v", err)
		}
	})

	t.Run("OriginFromTheConfig", func(t *testing.T) {
		r := newRunRig(t)
		r.cfg.SeatGate.Origin = "https://another-seat.example.test"
		mc := r.build(homeclient.LocalActivation{})
		if mc.Seat == nil || mc.Seat.Origin != "https://another-seat.example.test" {
			t.Fatalf("seat %+v", mc.Seat)
		}
		// Without seat_gate in the config there is no seat and no gate.
		r2 := newRunRig(t)
		r2.cfg.SeatGate = nil
		mc2 := r2.build(homeclient.LocalActivation{})
		if mc2.Seat != nil {
			t.Fatalf("seat %+v", mc2.Seat)
		}
		c := runComposed(t, mc2, filepath.Join(r2.base, "anchor"), nil)
		if len(c.served) != 0 || !strings.Contains(c.text(), "no seat_gate") {
			t.Fatalf("served %d, log:\n%s", len(c.served), c.text())
		}
	})

	t.Run("IdentityMadeOnceAndKept", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		anchor := filepath.Join(r.base, "anchor")
		first := runComposed(t, mc, anchor, nil)
		second := runComposed(t, mc, anchor, nil)
		if len(first.served) != 1 || len(second.served) != 1 {
			t.Fatal("the gate was not served")
		}
		fp := first.served[0].Identity.Fingerprint()
		if second.served[0].Identity.Fingerprint() != fp {
			t.Fatal("the second run has another identity")
		}
		if strings.Count(first.text()+second.text(), "made the gate's identity") != 1 || !strings.Contains(first.text(), fp) {
			t.Fatalf("logs:\n%s\n%s", first.text(), second.text())
		}
		for _, name := range []string{seatgate.KeyFile, seatgate.CertFile} {
			st, err := os.Lstat(filepath.Join(mc.GateDir, name))
			if err != nil || st.Mode().Perm() != 0o600 {
				t.Fatalf("%s: %v %v", name, st, err)
			}
		}
	})

	t.Run("DamagedIdentityGateOff", func(t *testing.T) {
		r := newRunRig(t)
		mc := r.build(homeclient.LocalActivation{})
		if err := os.MkdirAll(mc.GateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cert := filepath.Join(mc.GateDir, seatgate.CertFile)
		damaged := []byte("not a certificate\n")
		if err := os.WriteFile(cert, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		c := runComposed(t, mc, filepath.Join(r.base, "anchor"), nil)
		if len(c.served) != 0 || !strings.Contains(c.text(), "damaged or partial") {
			t.Fatalf("served %d, log:\n%s", len(c.served), c.text())
		}
		if got, _ := os.ReadFile(cert); !bytes.Equal(got, damaged) {
			t.Fatal("the damaged identity was replaced")
		}
		if _, err := os.Lstat(filepath.Join(mc.GateDir, seatgate.KeyFile)); !os.IsNotExist(err) {
			t.Fatalf("a key was made beside the damaged certificate: %v", err)
		}
	})
}
