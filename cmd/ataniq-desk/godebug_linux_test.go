package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

// The renderer refuses any descriptor above 2, and the Go runtime keeps the
// cgroup's CPU-limit files open unless the program turns that off. The host
// running the tests may have no such file, so LateRendererInheritsThreeFDs
// cannot be the only guard: this checks the directive itself, which `go test`
// takes from the package under test as it does for the built binary.
func TestRuntimeKeepsNoCgroupDescriptor(t *testing.T) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Skip("no build information in this binary")
	}
	var godebug string
	for _, s := range bi.Settings {
		if s.Key == "DefaultGODEBUG" {
			godebug = s.Value
		}
	}
	found := false
	for _, kv := range strings.Split(godebug, ",") {
		if kv == "containermaxprocs=0" {
			found = true
		}
	}
	if !found {
		t.Fatalf("DefaultGODEBUG = %q, want it to hold containermaxprocs=0 (doc.go's //go:debug line)", godebug)
	}
}
