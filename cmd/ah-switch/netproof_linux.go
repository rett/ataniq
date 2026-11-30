//go:build linux && (amd64 || arm64)

package main

import (
	"fmt"
	"io"
	"net/netip"

	"ataniq/internal/authorityhost/netproof"
	"ataniq/internal/authorityhost/switcher"
)

// netproofSource is what netproof reads: the running host (systemctl, /proc
// and the kernel). The tests replace it with a fake.
var netproofSource netproof.Source = netproof.System{}

// runNetproof runs the proof for the unit with the one allowed address and
// prints its report, which the proof escapes, or the refusal, escaped. It
// exits ExitOK only on a full proof whose report was written whole.
func runNetproof(unit string, addr netip.Addr, stdout io.Writer) int {
	report, err := netproof.Prove(netproofSource, unit, addr)
	if err != nil {
		fmt.Fprintf(stdout, "netproof: REFUSED: %s\n", switcher.EscapeLine(err.Error()))
		fmt.Fprintf(stdout, "result: no proof; the fetch client must not start\n")
		return switcher.ExitFailed
	}
	if _, err := io.WriteString(stdout, report); err != nil {
		return switcher.ExitFailed
	}
	return switcher.ExitOK
}
