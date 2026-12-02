package main

import (
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

// managedSeat is the seat gate's part of the daemon's configuration: the
// config's address and origin (nil without seat_gate), and the layout's root
// pin file and roster anchor. The one trust source rule (with the anchor
// present the gate is off and neither the origin, the pin file nor the key
// list is read; N6 S8, rev. 1 M5) is the daemon's composition's, which reads
// the anchor, the pins and the gate's identity itself: this file passes paths
// and values only.
func managedSeat(c managedConfig, l hostlayout.Layout) (seat *leaddaemon.ManagedSeat, pins, anchor string) {
	if c.SeatGate != nil {
		seat = &leaddaemon.ManagedSeat{Addr: c.SeatGate.Address, Origin: c.SeatGate.Origin}
	}
	return seat, l.SeatPins, l.RosterAnchor
}
