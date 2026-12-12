//go:build linux && !ataniq_devlaunch

package main

import (
	"io"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/packfs"
	"ataniq/internal/renderbroker/rbstate"
)

const optionalAnchor = false

// devTransport is the stand-in switch of a dev build (devlaunch_linux.go). A
// build without the dev launch tag, the release among them, has none: it
// reads no file and answers nil, so the broker always sends through the
// transport selectTransport chooses, and the stand-in provider is not in its
// closure.
func devTransport(hostlayout.Layout, *packfs.Registry, func(string, ...any)) (rbstate.Transport, error) {
	return nil, nil
}

// devStart is the start check of a dev launch build (devlaunch_linux.go). A
// build without the dev launch tag, the release among them, has none: it
// returns nil, writes nothing and reads no file.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }
