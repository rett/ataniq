//go:build !linux

package main

import (
	"fmt"
	"io"
)

func run(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "ataniq-launcher: Linux only")
	return 1
}
