//go:build !(linux && (amd64 || arm64))

package main

import (
	"fmt"
	"io"
	"net/netip"

	"ataniq/internal/authorityhost/switcher"
)

// runNetproof refuses: the kernel query of the proof is built only for Linux
// on amd64 and arm64.
func runNetproof(unit string, addr netip.Addr, stdout io.Writer) int {
	fmt.Fprintf(stdout, "netproof: REFUSED: the proof runs only on Linux, amd64 or arm64\n")
	fmt.Fprintf(stdout, "result: no proof; the fetch client must not start\n")
	return switcher.ExitFailed
}
