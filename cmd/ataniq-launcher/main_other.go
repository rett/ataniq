//go:build !linux

package main

import (
	"fmt"
	"io"
)

func entry(hostRoot string, args []string, stdout, stderr io.Writer) int {
	return run(args, stdout, stderr)
}

func run(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "ataniq-launcher: Linux only")
	return 1
}
