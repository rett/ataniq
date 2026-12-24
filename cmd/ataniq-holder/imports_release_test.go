//go:build linux && !ataniq_canary && !ataniq_devlaunch

package main

// guardListFlags are the flags of go list for this build: none.
var guardListFlags []string

// guardRepoDeps is the dependency list for the release build, which has
// neither the canary tag nor the dev launch tag.
func guardRepoDeps() []string { return scratchRepoDeps }
