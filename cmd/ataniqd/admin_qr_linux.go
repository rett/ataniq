package main

import (
	"strings"

	"ataniq/internal/qr"
)

// This file draws the pairing address as a QR code on root's terminal, the
// way the console's pairing view does: the code is only inside the drawn
// modules, never text. Light modules are drawn as filled cells and dark ones
// as empty, so that the code scans on a dark terminal, with a quiet zone of
// four modules. Each character holds two rows of modules: the upper half
// block, the lower half block, the full block or a space.

// adminQuiet is the quiet zone around the code, in modules.
const adminQuiet = 4

// The cells of two rows of modules, by which of the two is light.
const (
	adminCellBoth  = "█"
	adminCellUpper = "▀"
	adminCellLower = "▄"
	adminCellNone  = " "
)

// adminDrawQR encodes text at level M and returns the lines of its drawing.
func adminDrawQR(text string) ([]string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	n := code.Size() + 2*adminQuiet
	// light reports whether the module at x, y of the drawing (quiet zone
	// included) is light; below the drawing is dark, which draws nothing.
	light := func(x, y int) bool {
		if y >= n {
			return false
		}
		return !code.Module(x-adminQuiet, y-adminQuiet)
	}
	var lines []string
	for y := 0; y < n; y += 2 {
		var b strings.Builder
		for x := 0; x < n; x++ {
			switch up, down := light(x, y), light(x, y+1); {
			case up && down:
				b.WriteString(adminCellBoth)
			case up:
				b.WriteString(adminCellUpper)
			case down:
				b.WriteString(adminCellLower)
			default:
				b.WriteString(adminCellNone)
			}
		}
		lines = append(lines, b.String())
	}
	return lines, nil
}
